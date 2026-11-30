// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package apitest is test support for the handlers of jazo-api: an in-memory
// backend that records every call, so that a test can assert "no call was
// made". It must only be imported from tests and from the development server
// cmd/jazo-api-dev (never shipped, test/policy).
package apitest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

// FakeProduct is an in-memory implementation of api.ProductAPI. Seed it with
// AddTenant and AddModel; read what the handlers did with Calls, Tenant and
// Model. Fail makes one method return an error.
type FakeProduct struct {
	mu      sync.Mutex
	tenants map[string]*v1alpha1.Tenant
	models  map[string]*v1alpha1.ModelDeployment
	keys    map[string]*v1alpha1.ApiKey
	secrets map[string]fakeSecret
	uids    int
	calls   []string
	fail    map[string][]error
	rv      int

	// OnApplyTenant, when set, runs at the start of every ApplyTenant, before
	// the resourceVersion check: a test uses it to change the tenant between
	// the handler's read and its write.
	OnApplyTenant func(*v1alpha1.Tenant)
	applied       []string
	keyWait       time.Duration
	// BlockWait makes WaitOwnedKeySecret block until its context ends, like a
	// Get that hangs.
	BlockWait bool

	// OnCreateKey, when set, runs at the end of every CreateKey, with the key
	// as stored (UID included): a test uses it to play the operator and add
	// the Secret of the key with AddSecret.
	OnCreateKey func(*FakeProduct, *v1alpha1.ApiKey)
}

type fakeSecret struct {
	value string
	owner types.UID
}

// NewFake returns an empty backend.
func NewFake() *FakeProduct {
	return &FakeProduct{tenants: map[string]*v1alpha1.Tenant{}, models: map[string]*v1alpha1.ModelDeployment{}, keys: map[string]*v1alpha1.ApiKey{}, secrets: map[string]fakeSecret{}, fail: map[string][]error{}}
}

// AddTenant seeds a tenant.
// AddTenant implements api.ProductAPI.
func (f *FakeProduct) AddTenant(t *v1alpha1.Tenant) *FakeProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rv++
	c := t.DeepCopy()
	c.ResourceVersion = strconv.Itoa(f.rv)
	f.tenants[t.Name] = c
	return f
}

// AddModel seeds a ModelDeployment.
// AddModel implements api.ProductAPI.
func (f *FakeProduct) AddModel(md *v1alpha1.ModelDeployment) *FakeProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.models[md.Namespace+"/"+md.Name] = md.DeepCopy()
	return f
}

// AddKey seeds an ApiKey (its UID is set when empty).
func (f *FakeProduct) AddKey(k *v1alpha1.ApiKey) *FakeProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := k.DeepCopy()
	if c.UID == "" {
		f.uids++
		c.UID = types.UID(fmt.Sprintf("uid-%d", f.uids))
	}
	f.keys[c.Namespace+"/"+c.Name] = c
	return f
}

// AddSecret seeds the Secret ns/name holding value, controlled by owner.
func (f *FakeProduct) AddSecret(ns, name, value string, owner types.UID) *FakeProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[ns+"/"+name] = fakeSecret{value: value, owner: owner}
	return f
}

// Key returns a copy of the stored ApiKey.
func (f *FakeProduct) Key(ns, name string) (*v1alpha1.ApiKey, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k, ok := f.keys[ns+"/"+name]
	if !ok {
		return nil, false
	}
	return k.DeepCopy(), true
}

// Fail makes the next calls of method (its Go name, "GetTenant"…) return the
// given errors, one per call; the method works again once they are used up.
// Fail implements api.ProductAPI.
func (f *FakeProduct) Fail(method string, errs ...error) *FakeProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[method] = append(f.fail[method], errs...)
	return f
}

// Calls lists every call made, as "Method(args)", in order.
// Calls implements api.ProductAPI.
func (f *FakeProduct) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Writes lists the calls that change state.
// Writes implements api.ProductAPI.
func (f *FakeProduct) Writes() []string {
	var out []string
	for _, c := range f.Calls() {
		for _, p := range []string{"Apply", "Create", "Delete", "AddAllowed", "RemoveAllowed"} {
			if strings.HasPrefix(c, p) {
				out = append(out, c)
			}
		}
	}
	return out
}

// Tenant returns a copy of the stored tenant.
// Tenant implements api.ProductAPI.
func (f *FakeProduct) Tenant(name string) (*v1alpha1.Tenant, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tenants[name]
	if !ok {
		return nil, false
	}
	return t.DeepCopy(), true
}

// Model returns a copy of the stored ModelDeployment.
// Model implements api.ProductAPI.
func (f *FakeProduct) Model(ns, name string) (*v1alpha1.ModelDeployment, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.models[ns+"/"+name]
	if !ok {
		return nil, false
	}
	return m.DeepCopy(), true
}

// begin records the call and returns the error injected for it, if any.
// begin implements api.ProductAPI.
func (f *FakeProduct) begin(method, args string) error {
	f.calls = append(f.calls, method+"("+args+")")
	if q := f.fail[method]; len(q) > 0 {
		f.fail[method] = q[1:]
		return q[0]
	}
	return nil
}

var (
	keyGR    = schema.GroupResource{Group: "jazo.ai", Resource: "apikeys"}
	tenantGR = schema.GroupResource{Group: "jazo.ai", Resource: "tenants"}
	modelGR  = schema.GroupResource{Group: "jazo.ai", Resource: "modeldeployments"}
)

// ListTenants implements api.ProductAPI.
func (f *FakeProduct) ListTenants(context.Context) ([]v1alpha1.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ListTenants", ""); err != nil {
		return nil, err
	}
	var out []v1alpha1.Tenant
	for _, t := range f.tenants {
		out = append(out, *t.DeepCopy())
	}
	slices.SortFunc(out, func(a, b v1alpha1.Tenant) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// GetTenant implements api.ProductAPI.
func (f *FakeProduct) GetTenant(_ context.Context, name string) (*v1alpha1.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("GetTenant", name); err != nil {
		return nil, err
	}
	t, ok := f.tenants[name]
	if !ok {
		return nil, apierrors.NewNotFound(tenantGR, name)
	}
	return t.DeepCopy(), nil
}

// AppliedVersions lists the resourceVersion received by each ApplyTenant.
func (f *FakeProduct) AppliedVersions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.applied)
}

// CreateTenant implements api.ProductAPI: AlreadyExists when the name is taken.
func (f *FakeProduct) CreateTenant(_ context.Context, t *v1alpha1.Tenant) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("CreateTenant", t.Name); err != nil {
		return err
	}
	if _, ok := f.tenants[t.Name]; ok {
		return apierrors.NewAlreadyExists(tenantGR, t.Name)
	}
	f.rv++
	c := t.DeepCopy()
	c.ResourceVersion = strconv.Itoa(f.rv)
	f.tenants[t.Name] = c
	return nil
}

// ApplyTenant creates or replaces the spec; a ResourceVersion that is not
// the stored one is a Conflict, as with server-side apply.
func (f *FakeProduct) ApplyTenant(_ context.Context, t *v1alpha1.Tenant) error {
	if f.OnApplyTenant != nil {
		f.OnApplyTenant(t)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, t.ResourceVersion)
	if err := f.begin("ApplyTenant", t.Name); err != nil {
		return err
	}
	if cur, ok := f.tenants[t.Name]; ok && t.ResourceVersion != "" && t.ResourceVersion != cur.ResourceVersion {
		return apierrors.NewConflict(tenantGR, t.Name, fmt.Errorf("resourceVersion mismatch"))
	}
	f.rv++
	c := t.DeepCopy()
	if cur, ok := f.tenants[t.Name]; ok {
		c.Status = cur.Status
	}
	c.ResourceVersion = strconv.Itoa(f.rv)
	f.tenants[t.Name] = c
	return nil
}

// DeleteTenant implements api.ProductAPI.
func (f *FakeProduct) DeleteTenant(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("DeleteTenant", name); err != nil {
		return err
	}
	if _, ok := f.tenants[name]; !ok {
		return apierrors.NewNotFound(tenantGR, name)
	}
	delete(f.tenants, name)
	return nil
}

// ListModelDeployments implements api.ProductAPI.
func (f *FakeProduct) ListModelDeployments(context.Context) ([]v1alpha1.ModelDeployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ListModelDeployments", ""); err != nil {
		return nil, err
	}
	var out []v1alpha1.ModelDeployment
	for _, m := range f.models {
		out = append(out, *m.DeepCopy())
	}
	slices.SortFunc(out, func(a, b v1alpha1.ModelDeployment) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return out, nil
}

// GetModelDeployment implements api.ProductAPI.
func (f *FakeProduct) GetModelDeployment(_ context.Context, ns, name string) (*v1alpha1.ModelDeployment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("GetModelDeployment", ns+"/"+name); err != nil {
		return nil, err
	}
	m, ok := f.models[ns+"/"+name]
	if !ok {
		return nil, apierrors.NewNotFound(modelGR, name)
	}
	return m.DeepCopy(), nil
}

// ApplyModelDeployment implements api.ProductAPI.
func (f *FakeProduct) ApplyModelDeployment(_ context.Context, md *v1alpha1.ModelDeployment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ApplyModelDeployment", md.Namespace+"/"+md.Name); err != nil {
		return err
	}
	f.models[md.Namespace+"/"+md.Name] = md.DeepCopy()
	return nil
}

// DeleteModelDeployment implements api.ProductAPI.
func (f *FakeProduct) DeleteModelDeployment(_ context.Context, ns, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("DeleteModelDeployment", ns+"/"+name); err != nil {
		return err
	}
	if _, ok := f.models[ns+"/"+name]; !ok {
		return apierrors.NewNotFound(modelGR, name)
	}
	delete(f.models, ns+"/"+name)
	return nil
}

// AddAllowedModels implements api.ProductAPI.
func (f *FakeProduct) AddAllowedModels(_ context.Context, tenant string, names ...string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("AddAllowedModels", tenant+" "+strings.Join(names, ",")); err != nil {
		return nil, err
	}
	t, ok := f.tenants[tenant]
	if !ok {
		return nil, apierrors.NewNotFound(tenantGR, tenant)
	}
	var added []string
	for _, n := range names {
		if n != "" && !slices.Contains(t.Spec.AllowedModels, n) {
			t.Spec.AllowedModels = append(t.Spec.AllowedModels, n)
			added = append(added, n)
		}
	}
	slices.Sort(t.Spec.AllowedModels)
	slices.Sort(added)
	return added, nil
}

// RemoveAllowedModels implements api.ProductAPI.
func (f *FakeProduct) RemoveAllowedModels(_ context.Context, tenant string, names ...string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("RemoveAllowedModels", tenant+" "+strings.Join(names, ",")); err != nil {
		return nil, err
	}
	t, ok := f.tenants[tenant]
	if !ok {
		return nil, apierrors.NewNotFound(tenantGR, tenant)
	}
	var kept, removed []string
	for _, m := range t.Spec.AllowedModels {
		if slices.Contains(names, m) {
			removed = append(removed, m)
		} else {
			kept = append(kept, m)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	if len(kept) == 0 {
		return nil, product.ErrLastAllowedModels
	}
	t.Spec.AllowedModels = kept
	slices.Sort(removed)
	return removed, nil
}

// ListKeys implements api.ProductAPI.
func (f *FakeProduct) ListKeys(_ context.Context, tenant string) ([]v1alpha1.ApiKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ListKeys", tenant); err != nil {
		return nil, err
	}
	var out []v1alpha1.ApiKey
	for _, k := range f.keys {
		if k.Namespace == product.TenantNamespace(tenant) {
			out = append(out, *k.DeepCopy())
		}
	}
	slices.SortFunc(out, func(a, b v1alpha1.ApiKey) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// GetKey implements api.ProductAPI.
func (f *FakeProduct) GetKey(_ context.Context, tenant, name string) (*v1alpha1.ApiKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("GetKey", tenant+"/"+name); err != nil {
		return nil, err
	}
	k, ok := f.keys[product.TenantNamespace(tenant)+"/"+name]
	if !ok {
		return nil, apierrors.NewNotFound(keyGR, name)
	}
	return k.DeepCopy(), nil
}

// CreateKey implements api.ProductAPI: AlreadyExists when the name is taken;
// the key gets a fresh UID and a creation time.
func (f *FakeProduct) CreateKey(_ context.Context, k *v1alpha1.ApiKey) error {
	f.mu.Lock()
	if err := f.begin("CreateKey", k.Namespace+"/"+k.Name); err != nil {
		f.mu.Unlock()
		return err
	}
	if _, ok := f.keys[k.Namespace+"/"+k.Name]; ok {
		f.mu.Unlock()
		return apierrors.NewAlreadyExists(keyGR, k.Name)
	}
	f.uids++
	k.UID = types.UID(fmt.Sprintf("uid-%d", f.uids))
	k.CreationTimestamp = metav1.NewTime(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
	stored := k.DeepCopy()
	f.keys[k.Namespace+"/"+k.Name] = stored
	hook := f.OnCreateKey
	f.mu.Unlock()
	if hook != nil {
		hook(f, stored.DeepCopy())
	}
	return nil
}

// DeleteKey implements api.ProductAPI.
func (f *FakeProduct) DeleteKey(_ context.Context, tenant, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("DeleteKey", tenant+"/"+name); err != nil {
		return err
	}
	ns := product.TenantNamespace(tenant)
	if _, ok := f.keys[ns+"/"+name]; !ok {
		return apierrors.NewNotFound(keyGR, name)
	}
	delete(f.keys, ns+"/"+name)
	return nil
}

// WaitOwnedKeySecret implements api.ProductAPI without waiting: the Secret is
// there and controlled by owner, or the deadline has passed (ErrTimeout).
func (f *FakeProduct) WaitOwnedKeySecret(ctx context.Context, ns, name string, owner types.UID, timeout time.Duration) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keyWait = timeout
	if f.BlockWait {
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		return nil, ctx.Err()
	}
	if err := f.begin("WaitOwnedKeySecret", ns+"/"+name); err != nil {
		return nil, err
	}
	s, ok := f.secrets[ns+"/"+name]
	if !ok || owner == "" || s.owner != owner {
		return nil, fmt.Errorf("%w: Secret absent or not controlled by the ApiKey", product.ErrTimeout)
	}
	return []byte(s.value), nil
}

// LastKeyWait is the timeout of the last WaitOwnedKeySecret.
func (f *FakeProduct) LastKeyWait() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keyWait
}
