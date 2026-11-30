// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"jazo.ai/platform/api/v1alpha1"
)

func newFake(t *testing.T, funcs *interceptor.Funcs, objs ...client.Object) *Client {
	t.Helper()
	s, err := NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(&v1alpha1.Tenant{}, &v1alpha1.ApiKey{}, &v1alpha1.ModelDeployment{}).
		WithObjects(objs...)
	if funcs != nil {
		b = b.WithInterceptorFuncs(*funcs)
	}
	return &Client{C: b.Build(), Interval: time.Millisecond}
}

func TestApplyTenant_createsAndUpdates(t *testing.T) {
	ctx := context.Background()
	c := newFake(t, nil)
	tn := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       v1alpha1.TenantSpec{DisplayName: "Acme", TokenQuotaPerMonth: 1000, GPUQuota: resource.MustParse("1")},
	}
	if err := c.ApplyTenant(ctx, tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.DisplayName = "Acme SA"
	if err := c.ApplyTenant(ctx, tn); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetTenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.DisplayName != "Acme SA" || got.Spec.TokenQuotaPerMonth != 1000 || got.Spec.GPUQuota.String() != "1" {
		t.Errorf("spec = %+v", got.Spec)
	}
	list, err := c.ListTenants(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListTenants = %v, %v", list, err)
	}
	if err := c.DeleteTenant(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetTenant(ctx, "acme"); !apierrors.IsNotFound(err) {
		t.Errorf("GetTenant after delete: %v, want NotFound", err)
	}
}

func TestApplyTenant_usesFieldManagerJazoWithForce(t *testing.T) {
	var opts client.ApplyOptions
	funcs := &interceptor.Funcs{Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, o ...client.ApplyOption) error {
		opts.ApplyOptions(o)
		return cl.Apply(ctx, obj, o...)
	}}
	c := newFake(t, funcs)
	if err := c.ApplyTenant(context.Background(), &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}); err != nil {
		t.Fatal(err)
	}
	if opts.FieldManager != "jazo" || opts.Force == nil || !*opts.Force {
		t.Errorf("apply options = %+v, want field manager jazo and force", opts)
	}
}

func TestKeys_applyListDelete(t *testing.T) {
	ctx := context.Background()
	c := newFake(t, nil)
	for _, n := range []string{"b", "a"} {
		k := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: n}, Spec: v1alpha1.ApiKeySpec{Name: n}}
		if err := c.ApplyKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	other := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-other", Name: "x"}}
	if err := c.ApplyKey(ctx, other); err != nil {
		t.Fatal(err)
	}
	keys, err := c.ListKeys(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0].Name != "a" || keys[1].Name != "b" {
		t.Fatalf("ListKeys = %+v", keys)
	}
	if err := c.DeleteKey(ctx, "acme", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetKey(ctx, "acme", "a"); !apierrors.IsNotFound(err) {
		t.Errorf("GetKey after delete: %v", err)
	}
}

func TestModelDeployments_applyListAllNamespacesDelete(t *testing.T) {
	ctx := context.Background()
	c := newFake(t, nil)
	for _, ns := range []string{"tenant-acme", "jazo-models"} {
		md := &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "m"}, Spec: v1alpha1.ModelDeploymentSpec{Model: "x"}}
		if err := c.ApplyModelDeployment(ctx, md); err != nil {
			t.Fatal(err)
		}
	}
	list, err := c.ListModelDeployments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Namespace != "jazo-models" || list[1].Namespace != "tenant-acme" {
		t.Fatalf("ListModelDeployments = %+v", list)
	}
	if err := c.DeleteModelDeployment(ctx, "jazo-models", "m"); err != nil {
		t.Fatal(err)
	}
	if list, _ = c.ListModelDeployments(ctx); len(list) != 1 {
		t.Errorf("after delete: %d items", len(list))
	}
}

func TestWaitKeySecret(t *testing.T) {
	ctx := context.Background()
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "k-apikey"}, Data: map[string][]byte{"api-key": []byte("sk-1")}}
	c := newFake(t, nil, sec)
	v, err := c.WaitKeySecret(ctx, "tenant-acme", "k-apikey", time.Second)
	if err != nil || string(v) != "sk-1" {
		t.Fatalf("WaitKeySecret = %q, %v", v, err)
	}
	if _, err := c.WaitKeySecret(ctx, "tenant-acme", "missing", 20*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Errorf("missing secret: %v, want ErrTimeout", err)
	}
}

func TestWaitTenantReady(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := newFake(t, nil, tn)
	got, err := c.WaitTenantReady(ctx, "acme", 20*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || got == nil {
		t.Fatalf("not ready: %v, %v", got, err)
	}
	got.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Reconciled", LastTransitionTime: metav1.Now()}}
	if err := c.C.Status().Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WaitTenantReady(ctx, "acme", time.Second); err != nil {
		t.Errorf("ready: %v", err)
	}
}

func TestWaitGone(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	c := newFake(t, nil, tn)
	if err := c.WaitGone(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}, 20*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Errorf("present: %v, want ErrTimeout", err)
	}
	if err := c.DeleteTenant(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if err := c.WaitGone(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}, time.Second); err != nil {
		t.Errorf("gone: %v", err)
	}
}

func TestAddAllowedModels_idempotentSortedDeduped(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"z", "b"}}}
	c := newFake(t, nil, tn)
	added, err := c.AddAllowedModels(ctx, "default", "a", "b", "a")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added, []string{"a"}) {
		t.Errorf("added = %v, want [a]", added)
	}
	got, _ := c.GetTenant(ctx, "default")
	if !slices.Equal(got.Spec.AllowedModels, []string{"a", "b", "z"}) {
		t.Errorf("allowedModels = %v", got.Spec.AllowedModels)
	}
	rv := got.ResourceVersion
	added, err = c.AddAllowedModels(ctx, "default", "b", "a")
	if err != nil || len(added) != 0 {
		t.Fatalf("second call: %v, %v", added, err)
	}
	got, _ = c.GetTenant(ctx, "default")
	if got.ResourceVersion != rv {
		t.Error("an idempotent call must not write the Tenant")
	}
}

func TestAddAllowedModels_retriesOnConflictKeepingConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	var calls atomic.Int32
	funcs := &interceptor.Funcs{Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, o ...client.UpdateOption) error {
		if calls.Add(1) == 1 {
			// A concurrent writer adds a model between our read and our write.
			var other v1alpha1.Tenant
			if err := cl.Get(ctx, client.ObjectKeyFromObject(obj), &other); err != nil {
				return err
			}
			other.Spec.AllowedModels = append(other.Spec.AllowedModels, "concurrent")
			if err := cl.Update(ctx, &other); err != nil {
				return err
			}
		}
		return cl.Update(ctx, obj, o...)
	}}
	c := newFake(t, funcs, tn)
	if _, err := c.AddAllowedModels(ctx, "acme", "m"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("updates = %d, want 2 (one conflict, one retry)", calls.Load())
	}
	got, _ := c.GetTenant(ctx, "acme")
	if !slices.Equal(got.Spec.AllowedModels, []string{"concurrent", "m"}) {
		t.Errorf("allowedModels = %v, want both writes", got.Spec.AllowedModels)
	}
}

func TestAddAllowedModels_unknownTenant(t *testing.T) {
	c := newFake(t, nil)
	if _, err := c.AddAllowedModels(context.Background(), "nope", "m"); !apierrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

func TestNotInstalled(t *testing.T) {
	noKind := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "jazo.ai", Kind: "Tenant"}, SearchedVersions: []string{"v1alpha1"}}
	if !NotInstalled(fmt.Errorf("list: %w", noKind)) {
		t.Error("a NoKindMatchError must mean not installed")
	}
	gd := &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{v1alpha1.GroupVersion: errors.New("no matches")}}
	if !NotInstalled(gd) {
		t.Error("a failed discovery of jazo.ai must mean not installed")
	}
	other := &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{{Group: "metrics.k8s.io", Version: "v1beta1"}: errors.New("down")}}
	if NotInstalled(other) || NotInstalled(errors.New("boom")) {
		t.Error("other errors must not mean not installed")
	}
}

func TestRemoveAllowedModels_idempotent(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"a", "b", "z"}}}
	c := newFake(t, nil, tn)
	removed, err := c.RemoveAllowedModels(ctx, "default", "z", "a", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(removed, []string{"a", "z"}) {
		t.Errorf("removed = %v, want [a z]", removed)
	}
	got, _ := c.GetTenant(ctx, "default")
	if !slices.Equal(got.Spec.AllowedModels, []string{"b"}) {
		t.Errorf("allowedModels = %v, want [b]", got.Spec.AllowedModels)
	}
	rv := got.ResourceVersion
	removed, err = c.RemoveAllowedModels(ctx, "default", "a", "z")
	if err != nil || len(removed) != 0 {
		t.Fatalf("second call: %v, %v", removed, err)
	}
	got, _ = c.GetTenant(ctx, "default")
	if got.ResourceVersion != rv {
		t.Error("an idempotent call must not write the Tenant")
	}
}

func TestRemoveAllowedModels_retriesOnConflictKeepingConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"m", "n"}}}
	var calls atomic.Int32
	funcs := &interceptor.Funcs{Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, o ...client.UpdateOption) error {
		if calls.Add(1) == 1 {
			var other v1alpha1.Tenant
			if err := cl.Get(ctx, client.ObjectKeyFromObject(obj), &other); err != nil {
				return err
			}
			other.Spec.AllowedModels = append(other.Spec.AllowedModels, "concurrent")
			if err := cl.Update(ctx, &other); err != nil {
				return err
			}
		}
		return cl.Update(ctx, obj, o...)
	}}
	c := newFake(t, funcs, tn)
	if _, err := c.RemoveAllowedModels(ctx, "acme", "m"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("updates = %d, want 2 (one conflict, one retry)", calls.Load())
	}
	got, _ := c.GetTenant(ctx, "acme")
	if !slices.Equal(got.Spec.AllowedModels, []string{"concurrent", "n"}) {
		t.Errorf("allowedModels = %v, want [concurrent n]", got.Spec.AllowedModels)
	}
	if _, err := c.RemoveAllowedModels(ctx, "nope", "m"); !apierrors.IsNotFound(err) {
		t.Errorf("unknown tenant: err = %v, want NotFound", err)
	}
}

func TestRemoveAllowedModels_neverEmptiesTheList(t *testing.T) {
	ctx := context.Background()
	tn := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"a", "b"}}}
	c := newFake(t, nil, tn)
	removed, err := c.RemoveAllowedModels(ctx, "acme", "a", "b")
	if !errors.Is(err, ErrLastAllowedModels) || len(removed) != 0 {
		t.Fatalf("removed = %v, err = %v; want ErrLastAllowedModels", removed, err)
	}
	got, _ := c.GetTenant(ctx, "acme")
	if !slices.Equal(got.Spec.AllowedModels, []string{"a", "b"}) {
		t.Errorf("allowedModels = %v, want unchanged", got.Spec.AllowedModels)
	}
}

// Building the client makes no call: the pod of jazo-api starts while the
// Kubernetes API is unreachable.
func TestNewFromConfig_makesNoCall(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	url := srv.URL
	srv.Close() // nothing listens any more
	c, err := NewFromConfig(&rest.Config{Host: url})
	if err != nil || c == nil || c.C == nil {
		t.Fatalf("NewFromConfig: %v", err)
	}
	if _, err := c.ListTenants(context.Background()); err == nil {
		t.Error("a request to a dead API server must fail")
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests at construction", hits.Load())
	}
}

func TestProtectedTenant(t *testing.T) {
	for n, want := range map[string]bool{"default": true, "chat": true, "acme": false, "": false} {
		if ProtectedTenant(n) != want {
			t.Errorf("ProtectedTenant(%q) != %v", n, want)
		}
	}
}

func TestWaitOwnedKeySecret(t *testing.T) {
	ctx := context.Background()
	owned := func(uid string, value string) *corev1.Secret {
		yes := true
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "k-apikey",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "jazo.ai/v1alpha1", Kind: "ApiKey", Name: "k", UID: types.UID(uid), Controller: &yes}}},
			Data: map[string][]byte{"api-key": []byte(value)}}
	}
	c := newFake(t, nil, owned("uid-1", "sk-1"))
	if v, err := c.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-1", time.Second); err != nil || string(v) != "sk-1" {
		t.Fatalf("controlled Secret: %q, %v", v, err)
	}
	// The Secret of an earlier key of the same name (other UID) is never handed out.
	v, err := c.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-2", 20*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || v != nil || strings.Contains(err.Error(), "sk-1") {
		t.Errorf("Secret of another key: %q, %v; want nil and ErrTimeout without the value", v, err)
	}
	// No owner reference at all, or an empty wanted UID: refused too.
	bare := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "k-apikey"}, Data: map[string][]byte{"api-key": []byte("sk-2")}}
	if v, err := newFake(t, nil, bare).WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-1", 20*time.Millisecond); !errors.Is(err, ErrTimeout) || v != nil {
		t.Errorf("Secret without owner: %q, %v", v, err)
	}
	if v, err := c.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "", 20*time.Millisecond); !errors.Is(err, ErrTimeout) || v != nil {
		t.Errorf("empty UID: %q, %v", v, err)
	}
	// Absent, then issued while waiting.
	c = newFake(t, nil)
	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = c.C.Create(ctx, owned("uid-3", "sk-3"))
	}()
	if v, err := c.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-3", 5*time.Second); err != nil || string(v) != "sk-3" {
		t.Errorf("issued during the wait: %q, %v", v, err)
	}
}

// Forbidden (the Role of the API not in place yet) is waited out like an
// absent Secret; another failure ends the wait at once.
func TestWaitOwnedKeySecret_forbiddenIsATimeoutOtherErrorsAreNot(t *testing.T) {
	ctx := context.Background()
	gr := schema.GroupResource{Resource: "secrets"}
	forbidden := newFake(t, &interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
		return apierrors.NewForbidden(gr, "k-apikey", errors.New("no role"))
	}})
	_, err := forbidden.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-1", 20*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("forbidden: %v, want ErrTimeout naming the cause", err)
	}
	boom := newFake(t, &interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
		return apierrors.NewServiceUnavailable("down")
	}})
	if _, err := boom.WaitOwnedKeySecret(ctx, "tenant-acme", "k-apikey", "uid-1", time.Minute); errors.Is(err, ErrTimeout) || !apierrors.IsServiceUnavailable(err) {
		t.Errorf("unavailable: %v, want the error itself, at once", err)
	}
}

func TestCreateKey_neverOverwrites(t *testing.T) {
	ctx := context.Background()
	c := newFake(t, nil)
	k := func() *v1alpha1.ApiKey {
		return &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "ci"}, Spec: v1alpha1.ApiKeySpec{Name: "ci"}}
	}
	first := k()
	if err := c.CreateKey(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateKey(ctx, k()); !apierrors.IsAlreadyExists(err) {
		t.Errorf("second CreateKey: %v, want AlreadyExists", err)
	}
}

// The installer and jazo-api write the same Tenant (default, chat). With one
// field manager between them, an apply that omits a field the other one set
// removes it: the API's quota or removed model would be undone by the next
// `jazo install`, and the installer's annotation by the next PATCH. With a
// field manager each, neither touches what the other owns.
func TestApplyTenant_apiAndInstallerKeepEachOthersFields(t *testing.T) {
	const offered = "jazo.ai/shared-models-offered"
	ctx := context.Background()
	c := newFake(t, nil)
	as := func(manager string) *Client { return &Client{C: c.C, Interval: time.Millisecond, Manager: manager} }
	get := func() *v1alpha1.Tenant {
		t.Helper()
		got, err := c.GetTenant(ctx, "default")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// 1. The installer creates default: an annotation, no quota, two models.
	installer := func(models ...string) *v1alpha1.Tenant {
		return &v1alpha1.Tenant{
			ObjectMeta: metav1.ObjectMeta{Name: "default", Annotations: map[string]string{offered: "chat-default,qwen"}},
			Spec:       v1alpha1.TenantSpec{DisplayName: "Locataire par défaut", AllowedModels: models},
		}
	}
	if err := as(FieldManager).ApplyTenant(ctx, installer("chat-default", "qwen")); err != nil {
		t.Fatal(err)
	}

	// 2. A PATCH through the API: a quota, qwen removed. It applies the
	// object it read, without the annotation, as the handler does.
	patch := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "default", ResourceVersion: get().ResourceVersion},
		Spec:       v1alpha1.TenantSpec{DisplayName: "Locataire par défaut", TokenQuotaPerMonth: 5000, AllowedModels: []string{"chat-default"}},
	}
	if err := as(APIFieldManager).ApplyTenant(ctx, patch); err != nil {
		t.Fatal(err)
	}
	if got := get().Annotations[offered]; got != "chat-default,qwen" {
		t.Fatalf("annotation after the API write = %q, want the installer's", got)
	}

	// 3. The next install or upgrade: planTenant reads the models from the
	// object, the annotation lists qwen as already offered, the quota is not
	// in the manifest.
	next := installer(get().Spec.AllowedModels...)
	if err := as(FieldManager).ApplyTenant(ctx, next); err != nil {
		t.Fatal(err)
	}
	got := get()
	if got.Spec.TokenQuotaPerMonth != 5000 {
		t.Errorf("tokenQuotaPerMonth after the installer = %d, want 5000 (the API's)", got.Spec.TokenQuotaPerMonth)
	}
	if !slices.Equal(got.Spec.AllowedModels, []string{"chat-default"}) {
		t.Errorf("allowedModels after the installer = %v, want [chat-default]", got.Spec.AllowedModels)
	}
}

func TestClient_writesUseTheConfiguredFieldManager(t *testing.T) {
	var managers []string
	funcs := &interceptor.Funcs{
		Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, o ...client.ApplyOption) error {
			var opts client.ApplyOptions
			opts.ApplyOptions(o)
			managers = append(managers, "apply:"+opts.FieldManager)
			return cl.Apply(ctx, obj, o...)
		},
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, o ...client.CreateOption) error {
			var opts client.CreateOptions
			opts.ApplyOptions(o)
			managers = append(managers, "create:"+opts.FieldManager)
			return cl.Create(ctx, obj, o...)
		},
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, o ...client.UpdateOption) error {
			var opts client.UpdateOptions
			opts.ApplyOptions(o)
			managers = append(managers, "update:"+opts.FieldManager)
			return cl.Update(ctx, obj, o...)
		},
	}
	ctx := context.Background()
	c := newFake(t, funcs)
	c.Manager = APIFieldManager
	tn := func(n string) *v1alpha1.Tenant {
		return &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: n}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"a"}}}
	}
	key := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-t", Name: "k"}}
	for _, err := range []error{
		c.ApplyTenant(ctx, tn("one")), c.CreateTenant(ctx, tn("two")), c.CreateKey(ctx, key),
		func() error { _, err := c.AddAllowedModels(ctx, "two", "b"); return err }(),
		func() error { _, err := c.RemoveAllowedModels(ctx, "two", "a"); return err }(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"apply:jazo-api", "create:jazo-api", "create:jazo-api", "update:jazo-api", "update:jazo-api"}
	if !slices.Equal(managers, want) {
		t.Errorf("field managers = %v, want %v", managers, want)
	}
}
