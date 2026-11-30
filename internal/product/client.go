// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package product is the typed client of the jazo.ai product resources
// (Tenant, ApiKey, ModelDeployment) used by the jazo CLI: server-side apply
// under the field manager "jazo", listing, deletion and readiness waits.
package product

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crlog "sigs.k8s.io/controller-runtime/pkg/log"

	"jazo.ai/platform/api/v1alpha1"
)

// Names shared with the operator (internal/operator/common and
// internal/operator/apikey), repeated to keep the operator out of the CLI.
const (
	// FieldManager is the server-side apply field manager of the CLI.
	FieldManager = "jazo"
	// APIFieldManager is the field manager of jazo-api. It differs from the
	// CLI's on purpose: with the same name, an apply by the API that omits a
	// field the installer owns (the shared-models-offered annotation) removes
	// it, and an installer apply that omits one the API set (a quota) removes
	// that too.
	APIFieldManager = "jazo-api"
	// SharedNamespace holds the model instances shared by all tenants.
	SharedNamespace = "jazo-models"
	// DefaultTenant is the tenant created by `jazo install`.
	DefaultTenant = "default"
	// ChatTenant is the tenant of the chat interface, created by `jazo install`
	// and `jazo upgrade` (ADR 0007).
	ChatTenant = "chat"
	// KeySecretKey is the Secret key holding an issued API key.
	KeySecretKey = "api-key"
	// AdminKeyName is the ApiKey `jazo install` creates in the default tenant:
	// `jazo upgrade` relies on it, so the API never deletes it.
	AdminKeyName = "default-admin"

	defaultInterval = 2 * time.Second
)

// FluxKustomizationLabel marks the objects applied by a Flux Kustomization:
// deleting one by hand only lasts until the next reconciliation.
const FluxKustomizationLabel = "kustomize.toolkit.fluxcd.io/name"

// ProtectedTenant reports whether name is a tenant the platform itself relies
// on (default carries the administration key, chat the chat interface key):
// deleting it needs an explicit override (--force in the CLI) and is refused
// by the API.
func ProtectedTenant(name string) bool { return name == DefaultTenant || name == ChatTenant }

// ErrLastAllowedModels is returned by RemoveAllowedModels when the removal
// would leave the tenant without any allowed model: every ApiKey inheriting
// the list would then be revoked (an empty list is refused by the operator).
var ErrLastAllowedModels = errors.New("these are the last allowed models of the tenant")

// ErrTimeout is returned by the waits when the condition is not met in time.
var ErrTimeout = errors.New("délai dépassé")

// NotInstalled reports whether err means that the cluster does not serve the
// jazo.ai/v1alpha1 resources (an install older than the product CRDs).
func NotInstalled(err error) bool {
	var gd *discovery.ErrGroupDiscoveryFailed
	if errors.As(err, &gd) {
		for gv := range gd.Groups {
			if gv.Group == v1alpha1.GroupVersion.Group {
				return true
			}
		}
	}
	return meta.IsNoMatchError(err)
}

// TenantNamespace is the namespace the operator creates for a tenant.
func TenantNamespace(tenant string) string { return "tenant-" + tenant }

// KeySecretName is the Secret the operator writes for an ApiKey.
func KeySecretName(key string) string { return key + "-apikey" }

// ServedName is the model name LiteLLM serves for md: spec.model for a
// shared instance, "<tenant>/<spec.model>" for a dedicated one.
func ServedName(md *v1alpha1.ModelDeployment) string {
	if t, ok := strings.CutPrefix(md.Namespace, "tenant-"); ok {
		return t + "/" + md.Spec.Model
	}
	return md.Spec.Model
}

// Client wraps a controller-runtime client. Fields are exported so tests can
// inject the fake client.
type Client struct {
	C client.Client
	// Interval is the polling interval of the waits; zero means 2 s.
	Interval time.Duration
	// Manager is the field manager of every write (Apply, Create, Update);
	// empty means FieldManager.
	Manager string
}

// manager is the field manager the writes of c are made under.
func (c *Client) manager() string {
	if c.Manager == "" {
		return FieldManager
	}
	return c.Manager
}

// Option changes how NewFromConfig builds a Client.
type Option func(*Client)

// WithFieldManager makes every write of the Client use the field manager name.
func WithFieldManager(name string) Option { return func(c *Client) { c.Manager = name } }

// NewScheme returns the client-go scheme plus the jazo.ai/v1alpha1 types.
func NewScheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, err
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		return nil, err
	}
	return s, nil
}

// New builds a Client from a kubeconfig file. controller-runtime logs are
// discarded: the CLI output stays its own.
func New(kubeconfigPath string) (*Client, error) {
	crlog.SetLogger(logr.Discard())
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig %s: %w", kubeconfigPath, err)
	}
	s, err := NewScheme()
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		return nil, err
	}
	return &Client{C: c}, nil
}

// NewFromConfig builds a Client from a REST config (in-cluster or kubeconfig).
// It makes no call to the API server (kinds are mapped lazily), so a pod can
// start while the API server is briefly unreachable; a failure shows on the
// first request. controller-runtime logs are discarded.
func NewFromConfig(cfg *rest.Config, opts ...Option) (*Client, error) {
	crlog.SetLogger(logr.Discard())
	s, err := NewScheme()
	if err != nil {
		return nil, err
	}
	// client.New maps kinds lazily: no discovery call happens here.
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		return nil, err
	}
	pc := &Client{C: c}
	for _, o := range opts {
		o(pc)
	}
	return pc, nil
}

// ListTenants returns the tenants sorted by name.
func (c *Client) ListTenants(ctx context.Context) ([]v1alpha1.Tenant, error) {
	var l v1alpha1.TenantList
	if err := c.C.List(ctx, &l); err != nil {
		return nil, err
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.Tenant) int { return strings.Compare(a.Name, b.Name) })
	return l.Items, nil
}

// GetTenant reads a tenant.
func (c *Client) GetTenant(ctx context.Context, name string) (*v1alpha1.Tenant, error) {
	var t v1alpha1.Tenant
	if err := c.C.Get(ctx, client.ObjectKey{Name: name}, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateTenant creates t and fails with AlreadyExists when the name is taken:
// unlike ApplyTenant it never overwrites an existing tenant.
func (c *Client) CreateTenant(ctx context.Context, t *v1alpha1.Tenant) error {
	return c.C.Create(ctx, t, client.FieldOwner(c.manager()))
}

// ApplyTenant server-side applies the spec and metadata of t.
func (c *Client) ApplyTenant(ctx context.Context, t *v1alpha1.Tenant) error {
	return c.apply(ctx, t, "Tenant")
}

// DeleteTenant deletes a tenant; the operator finalizer removes its namespace.
func (c *Client) DeleteTenant(ctx context.Context, name string) error {
	return c.C.Delete(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name}})
}

// ListKeys returns the ApiKeys of a tenant sorted by name.
func (c *Client) ListKeys(ctx context.Context, tenant string) ([]v1alpha1.ApiKey, error) {
	var l v1alpha1.ApiKeyList
	if err := c.C.List(ctx, &l, client.InNamespace(TenantNamespace(tenant))); err != nil {
		return nil, err
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.ApiKey) int { return strings.Compare(a.Name, b.Name) })
	return l.Items, nil
}

// GetKey reads an ApiKey of a tenant.
func (c *Client) GetKey(ctx context.Context, tenant, name string) (*v1alpha1.ApiKey, error) {
	var k v1alpha1.ApiKey
	if err := c.C.Get(ctx, client.ObjectKey{Namespace: TenantNamespace(tenant), Name: name}, &k); err != nil {
		return nil, err
	}
	return &k, nil
}

// ApplyKey server-side applies the spec and metadata of k.
func (c *Client) ApplyKey(ctx context.Context, k *v1alpha1.ApiKey) error {
	return c.apply(ctx, k, "ApiKey")
}

// CreateKey creates k and fails with AlreadyExists when the name is taken:
// unlike ApplyKey it never touches an existing key. On return k carries the
// UID the API server gave it.
func (c *Client) CreateKey(ctx context.Context, k *v1alpha1.ApiKey) error {
	return c.C.Create(ctx, k, client.FieldOwner(c.manager()))
}

// DeleteKey deletes an ApiKey; the operator finalizer revokes the LiteLLM key.
func (c *Client) DeleteKey(ctx context.Context, tenant, name string) error {
	return c.C.Delete(ctx, &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: TenantNamespace(tenant), Name: name}})
}

// ListModelDeployments returns the ModelDeployments of all namespaces,
// sorted by namespace then name.
func (c *Client) ListModelDeployments(ctx context.Context) ([]v1alpha1.ModelDeployment, error) {
	var l v1alpha1.ModelDeploymentList
	if err := c.C.List(ctx, &l); err != nil {
		return nil, err
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.ModelDeployment) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return l.Items, nil
}

// GetModelDeployment reads a ModelDeployment.
func (c *Client) GetModelDeployment(ctx context.Context, ns, name string) (*v1alpha1.ModelDeployment, error) {
	var md v1alpha1.ModelDeployment
	if err := c.C.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &md); err != nil {
		return nil, err
	}
	return &md, nil
}

// ApplyModelDeployment server-side applies the spec and metadata of md.
func (c *Client) ApplyModelDeployment(ctx context.Context, md *v1alpha1.ModelDeployment) error {
	return c.apply(ctx, md, "ModelDeployment")
}

// DeleteModelDeployment deletes a ModelDeployment.
func (c *Client) DeleteModelDeployment(ctx context.Context, ns, name string) error {
	return c.C.Delete(ctx, &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}})
}

// WaitKeySecret polls the Secret ns/name until it holds a non-empty key and
// returns it, or ErrTimeout.
func (c *Client) WaitKeySecret(ctx context.Context, ns, name string, timeout time.Duration) ([]byte, error) {
	var key []byte
	err := c.poll(ctx, timeout, func() (bool, error) {
		var s corev1.Secret
		if err := c.C.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err != nil {
			return false, ignoreNotFound(err)
		}
		key = s.Data[KeySecretKey]
		return len(key) > 0, nil
	})
	return key, err
}

// WaitOwnedKeySecret is WaitKeySecret for the Secret ns/name of the ApiKey
// whose UID is owner: a Secret that is not controlled by that ApiKey (left by
// an earlier key of the same name, or made by somebody else) is never
// returned. An absent Secret, one that is not controlled by owner and a
// Forbidden answer (the Role of the API is not in place yet) are waited out,
// until ErrTimeout; the returned error then names the last cause, never a
// value. Any other failure ends the wait at once.
func (c *Client) WaitOwnedKeySecret(ctx context.Context, ns, name string, owner types.UID, timeout time.Duration) ([]byte, error) {
	var key []byte
	cause := "Secret absent"
	err := c.poll(ctx, timeout, func() (bool, error) {
		var s corev1.Secret
		switch err := c.C.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); {
		case apierrors.IsNotFound(err):
			cause = "Secret absent"
			return false, nil
		case apierrors.IsForbidden(err):
			cause = "read of the Secret forbidden"
			return false, nil
		case err != nil:
			return false, err
		}
		if ref := metav1.GetControllerOf(&s); owner == "" || ref == nil || ref.UID != owner {
			cause = "Secret not controlled by the ApiKey"
			return false, nil
		}
		key = s.Data[KeySecretKey]
		cause = "Secret empty"
		return len(key) > 0, nil
	})
	if errors.Is(err, ErrTimeout) {
		return nil, fmt.Errorf("%w: %s", ErrTimeout, cause)
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

// WaitTenantReady polls the tenant until its Ready condition is True. On
// ErrTimeout it also returns the last tenant read, to report why.
func (c *Client) WaitTenantReady(ctx context.Context, name string, timeout time.Duration) (*v1alpha1.Tenant, error) {
	var t *v1alpha1.Tenant
	err := c.poll(ctx, timeout, func() (bool, error) {
		got, err := c.GetTenant(ctx, name)
		if err != nil {
			return false, ignoreNotFound(err)
		}
		t = got
		return meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionReady), nil
	})
	return t, err
}

// WaitModelDeploymentReady polls the ModelDeployment until its Ready
// condition is True. On ErrTimeout it also returns the last object read.
func (c *Client) WaitModelDeploymentReady(ctx context.Context, ns, name string, timeout time.Duration) (*v1alpha1.ModelDeployment, error) {
	return c.WaitModelDeployment(ctx, ns, name, timeout, func(md *v1alpha1.ModelDeployment) bool {
		return meta.IsStatusConditionTrue(md.Status.Conditions, v1alpha1.ConditionReady)
	})
}

// WaitModelDeployment polls the ModelDeployment until done holds for it. On
// ErrTimeout it also returns the last ModelDeployment read, to report why.
func (c *Client) WaitModelDeployment(ctx context.Context, ns, name string, timeout time.Duration, done func(*v1alpha1.ModelDeployment) bool) (*v1alpha1.ModelDeployment, error) {
	var md *v1alpha1.ModelDeployment
	err := c.poll(ctx, timeout, func() (bool, error) {
		got, err := c.GetModelDeployment(ctx, ns, name)
		if err != nil {
			return false, ignoreNotFound(err)
		}
		md = got
		return done(md), nil
	})
	return md, err
}

// WaitGone polls until obj (only its namespace and name are used) no longer
// exists, or returns ErrTimeout.
func (c *Client) WaitGone(ctx context.Context, obj client.Object, timeout time.Duration) error {
	key := client.ObjectKeyFromObject(obj)
	return c.poll(ctx, timeout, func() (bool, error) {
		err := c.C.Get(ctx, key, obj)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}

// AddAllowedModels adds names to spec.allowedModels of a tenant, kept sorted
// and deduplicated, retrying on conflict. It returns the names actually added,
// sorted, and writes nothing when there is none.
func (c *Client) AddAllowedModels(ctx context.Context, tenant string, names ...string) ([]string, error) {
	var added []string
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		t, err := c.GetTenant(ctx, tenant)
		if err != nil {
			return err
		}
		added = nil
		models := slices.Clone(t.Spec.AllowedModels)
		for _, n := range names {
			if n != "" && !slices.Contains(models, n) {
				models = append(models, n)
				added = append(added, n)
			}
		}
		slices.Sort(models)
		slices.Sort(added)
		if len(added) == 0 && slices.Equal(models, t.Spec.AllowedModels) {
			return nil
		}
		t.Spec.AllowedModels = models
		return c.C.Update(ctx, t, client.FieldOwner(c.manager()))
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

// RemoveAllowedModels removes names from spec.allowedModels of a tenant, kept
// sorted, retrying on conflict. It returns the names actually removed, sorted,
// and writes nothing when there is none. It never empties the list: it then
// writes nothing and returns ErrLastAllowedModels.
func (c *Client) RemoveAllowedModels(ctx context.Context, tenant string, names ...string) ([]string, error) {
	var removed []string
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		t, err := c.GetTenant(ctx, tenant)
		if err != nil {
			return err
		}
		removed = nil
		models := make([]string, 0, len(t.Spec.AllowedModels))
		for _, m := range t.Spec.AllowedModels {
			if slices.Contains(names, m) {
				if !slices.Contains(removed, m) {
					removed = append(removed, m)
				}
				continue
			}
			models = append(models, m)
		}
		if len(removed) == 0 {
			return nil
		}
		if len(models) == 0 {
			removed = nil
			return ErrLastAllowedModels
		}
		slices.Sort(removed)
		slices.Sort(models)
		t.Spec.AllowedModels = models
		return c.C.Update(ctx, t, client.FieldOwner(c.manager()))
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// OwnerTenant is the tenant whose allowedModels list the names of a
// ModelDeployment of namespace ns: the default tenant for the shared
// namespace, "<t>" for "tenant-<t>", empty otherwise.
func OwnerTenant(ns string) string {
	if ns == SharedNamespace {
		return DefaultTenant
	}
	if t, ok := strings.CutPrefix(ns, "tenant-"); ok {
		return t
	}
	return ""
}

// DeclaredNames are the names a ModelDeployment declares: its served name and its aliases.
func DeclaredNames(md *v1alpha1.ModelDeployment) []string {
	return append([]string{ServedName(md)}, md.Spec.Aliases...)
}

// apply server-side applies obj as kind, forcing ownership. The object is
// sent without the fields a typed struct always carries: status, a null
// creationTimestamp and a zero gpuQuota.
func (c *Client) apply(ctx context.Context, obj client.Object, kind string) error {
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	u := &unstructured.Unstructured{}
	if err := json.Unmarshal(raw, &u.Object); err != nil {
		return err
	}
	u.SetAPIVersion(v1alpha1.GroupVersion.String())
	u.SetKind(kind)
	delete(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	if q, ok, _ := unstructured.NestedString(u.Object, "spec", "gpuQuota"); ok && q == "0" {
		unstructured.RemoveNestedField(u.Object, "spec", "gpuQuota")
	}
	return c.C.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(c.manager()), client.ForceOwnership)
}

// poll calls done every interval until it reports true, returning ErrTimeout
// after timeout and the context error if ctx ends first.
func (c *Client) poll(ctx context.Context, timeout time.Duration, done func() (bool, error)) error {
	interval := c.Interval
	if interval == 0 {
		interval = defaultInterval
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return ErrTimeout
		case <-time.After(interval):
		}
	}
}

func ignoreNotFound(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
