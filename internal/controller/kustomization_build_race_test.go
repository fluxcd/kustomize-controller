/*
Copyright 2026 The Flux authors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kustomizev1 "github.com/fluxcd/kustomize-controller/api/v1"
)

func TestKustomizationReconciler_BuildConcurrentOpenAPI(t *testing.T) {
	g := NewWithT(t)

	workDir := t.TempDir()
	g.Expect(os.WriteFile(filepath.Join(workDir, "kustomization.yaml"), []byte(`apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - widget.yaml
`), 0o600)).To(Succeed())

	// Use a custom resource (CRD) kind not present in kyaml's precomputed
	// built-in namespaceability map so GetGvk/Replace queries kyaml's global
	// OpenAPI schema.
	g.Expect(os.WriteFile(filepath.Join(workDir, "widget.yaml"), []byte(`apiVersion: example.com/v1
kind: Widget
metadata:
  name: my-widget
  namespace: default
spec:
  env: ${ENV}
`), 0o600)).To(Succeed())

	s := runtime.NewScheme()
	g.Expect(kustomizev1.AddToScheme(s)).To(Succeed())
	fakeClient := fake.NewClientBuilder().WithScheme(s).Build()

	t.Run("postBuild Replace concurrent with SecureBuild", func(t *testing.T) {
		g := NewWithT(t)
		r := &KustomizationReconciler{
			Client: fakeClient,
		}
		obj := &kustomizev1.Kustomization{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-ks",
				Namespace: "default",
			},
			Spec: kustomizev1.KustomizationSpec{
				PostBuild: &kustomizev1.PostBuild{
					Substitute: map[string]string{
						"ENV": "prod",
					},
				},
			},
		}
		uMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		g.Expect(err).NotTo(HaveOccurred())
		u := unstructured.Unstructured{Object: uMap}

		const workers = 4
		const iterations = 15

		var wg sync.WaitGroup
		errCh := make(chan error, workers*iterations)

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range iterations {
					out, buildErr := r.build(context.Background(), obj, u, workDir, workDir)
					if buildErr != nil {
						errCh <- buildErr
						return
					}
					if len(out) == 0 {
						errCh <- os.ErrInvalid
						return
					}
				}
			}()
		}

		wg.Wait()
		close(errCh)

		for buildErr := range errCh {
			g.Expect(buildErr).NotTo(HaveOccurred())
		}
	})

	t.Run("postBuild error GetGvk concurrent with SecureBuild", func(t *testing.T) {
		g := NewWithT(t)
		r := &KustomizationReconciler{
			Client:              fakeClient,
			StrictSubstitutions: true,
		}
		obj := &kustomizev1.Kustomization{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-ks-strict",
				Namespace: "default",
			},
			Spec: kustomizev1.KustomizationSpec{
				PostBuild: &kustomizev1.PostBuild{
					SubstituteFrom: []kustomizev1.SubstituteReference{
						{
							Kind: "ConfigMap",
							Name: "missing-cm",
						},
					},
				},
			},
		}
		uMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
		g.Expect(err).NotTo(HaveOccurred())
		u := unstructured.Unstructured{Object: uMap}

		const workers = 4
		const iterations = 10

		var wg sync.WaitGroup
		errCh := make(chan error, workers*iterations)

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range iterations {
					_, buildErr := r.build(context.Background(), obj, u, workDir, workDir)
					if buildErr == nil {
						errCh <- os.ErrInvalid
						return
					}
				}
			}()
		}

		wg.Wait()
		close(errCh)

		for buildErr := range errCh {
			g.Expect(buildErr).NotTo(HaveOccurred())
		}
	})
}
