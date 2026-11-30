// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const testManifests = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: cfg
  namespace: demo
data:
  a: b
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  replicas: 1
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
status:
  conditions:
    - type: Established
      status: "True"
`

func testMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper(nil)
	m.Add(schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}, meta.RESTScopeRoot)
	m.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	m.Add(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, meta.RESTScopeNamespace)
	return m
}

// newApplyFake returns a dynamic fake whose tracker does not implement server
// side apply: a reactor stores the applied object (create or update).
func newApplyFake() *dynamicfake.FakeDynamicClient {
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dyn.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pa, ok := action.(k8stesting.PatchAction)
		if !ok || pa.GetPatchType() != types.ApplyPatchType {
			return false, nil, nil
		}
		obj := &unstructured.Unstructured{}
		if err := json.Unmarshal(pa.GetPatch(), &obj.Object); err != nil {
			return true, nil, err
		}
		gvr, ns := pa.GetResource(), pa.GetNamespace()
		tr := dyn.Tracker()
		if _, err := tr.Get(gvr, ns, pa.GetName()); err == nil {
			return true, obj, tr.Update(gvr, obj, ns)
		}
		return true, obj, tr.Create(gvr, obj, ns)
	})
	return dyn
}

func TestApplyYAML_appliesEachDocument(t *testing.T) {
	dyn := newApplyFake()
	c := &Client{Dynamic: dyn, Mapper: testMapper(), crdTimeout: time.Second}

	got, err := c.ApplyYAML(context.Background(), []byte(testManifests))
	if err != nil {
		t.Fatalf("ApplyYAML: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 applied, got %d: %+v", len(got), got)
	}
	if got[0].GVK.Kind != "CustomResourceDefinition" || got[0].Name != "widgets.example.com" {
		t.Errorf("CRD must be applied first, got %+v", got[0])
	}
	if got[1].GVK.Kind != "ConfigMap" || got[1].Namespace != "demo" || got[1].Name != "cfg" {
		t.Errorf("unexpected second result %+v", got[1])
	}
	if got[2].GVK.Kind != "Deployment" || got[2].Namespace != "default" || got[2].Name != "web" {
		t.Errorf("namespaced object without namespace must default, got %+v", got[2])
	}

	var patched []string
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" {
			patched = append(patched, a.GetResource().Resource)
		}
	}
	if len(patched) != 3 || patched[0] != "customresourcedefinitions" {
		t.Errorf("patch order = %v, want CRD first of 3", patched)
	}
}

func TestApplyYAML_crdNeverEstablished(t *testing.T) {
	dyn := newApplyFake()
	c := &Client{Dynamic: dyn, Mapper: testMapper(), crdTimeout: 50 * time.Millisecond}
	crd := `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
`
	_, err := c.ApplyYAML(context.Background(), []byte(crd))
	if err == nil {
		t.Fatal("expected error when CRD never becomes Established")
	}
}

func TestEnsureNamespace_ignoresAlreadyExists(t *testing.T) {
	c := &Client{Typed: kubefake.NewSimpleClientset()}
	for range 2 {
		if err := c.EnsureNamespace(context.Background(), "demo"); err != nil {
			t.Fatalf("EnsureNamespace: %v", err)
		}
	}
	if _, err := c.Typed.CoreV1().Namespaces().Get(context.Background(), "demo", metav1.GetOptions{}); err != nil {
		t.Fatalf("namespace missing: %v", err)
	}
}

func TestEnsureSecret_doesNotOverwrite(t *testing.T) {
	existing := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "demo"},
		Data:       map[string][]byte{"k": []byte("old")},
	}
	c := &Client{Typed: kubefake.NewSimpleClientset(existing)}
	ctx := context.Background()

	got, created, err := c.EnsureSecret(ctx, "demo", "s", map[string][]byte{"k": []byte("new")})
	if err != nil {
		t.Fatalf("EnsureSecret: %v", err)
	}
	if created || string(got["k"]) != "old" {
		t.Errorf("created=%v existing=%q, want false/old", created, got["k"])
	}
	s, _ := c.Typed.CoreV1().Secrets("demo").Get(ctx, "s", metav1.GetOptions{})
	if string(s.Data["k"]) != "old" {
		t.Errorf("secret was modified: %q", s.Data["k"])
	}

	got, created, err = c.EnsureSecret(ctx, "demo", "fresh", map[string][]byte{"k": []byte("v")})
	if err != nil || !created || string(got["k"]) != "v" {
		t.Errorf("fresh secret: got=%v created=%v err=%v", got, created, err)
	}
	s, err = c.Typed.CoreV1().Secrets("demo").Get(ctx, "fresh", metav1.GetOptions{})
	if err != nil || s.Type != corev1.SecretTypeOpaque {
		t.Errorf("fresh secret not stored as Opaque: %+v err=%v", s, err)
	}
}

func TestEnsureConfigMap_overwrites(t *testing.T) {
	c := &Client{Typed: kubefake.NewClientset()}
	ctx := context.Background()
	if err := c.EnsureConfigMap(ctx, "demo", "cfg", map[string]string{"a": "1"}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if err := c.EnsureConfigMap(ctx, "demo", "cfg", map[string]string{"a": "2"}); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	cm, err := c.Typed.CoreV1().ConfigMaps("demo").Get(ctx, "cfg", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cm.Data["a"] != "2" {
		t.Errorf("data = %v, want a=2", cm.Data)
	}
	got, err := c.ReadConfigMap(ctx, "demo", "cfg")
	if err != nil || got["a"] != "2" {
		t.Errorf("ReadConfigMap = %v, %v", got, err)
	}
	if _, err := c.ReadConfigMap(ctx, "demo", "absent"); err == nil {
		t.Error("ReadConfigMap of an absent ConfigMap succeeded")
	}
}

func TestReadSecretKey_missingKey(t *testing.T) {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "demo"},
		Data:       map[string][]byte{"present": []byte("v")},
	}
	c := &Client{Typed: kubefake.NewSimpleClientset(s)}
	ctx := context.Background()

	v, err := c.ReadSecretKey(ctx, "demo", "s", "present")
	if err != nil || string(v) != "v" {
		t.Fatalf("present: %q %v", v, err)
	}
	_, err = c.ReadSecretKey(ctx, "demo", "s", "absent")
	if err == nil || !contains(err.Error(), "absent") {
		t.Errorf("want error naming key, got %v", err)
	}
	_, err = c.ReadSecretKey(ctx, "demo", "nope", "k")
	if !apierrors.IsNotFound(unwrapAll(err)) {
		t.Errorf("want not-found error, got %v", err)
	}
}
