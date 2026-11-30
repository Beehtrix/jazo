// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"jazo.ai/platform/api/v1alpha1"
)

// ProductAPI is the backend of the tenant, key and model routes: the calls
// the handlers make on the Kubernetes API. *product.Client satisfies it; the
// tests use apitest.FakeProduct. The handlers never reach the cluster by any
// other way, so what the API may do is what this interface lists (and what
// platform-core/product/api/rbac.yaml grants).
type ProductAPI interface {
	ListTenants(ctx context.Context) ([]v1alpha1.Tenant, error)
	GetTenant(ctx context.Context, name string) (*v1alpha1.Tenant, error)
	CreateTenant(ctx context.Context, t *v1alpha1.Tenant) error
	ApplyTenant(ctx context.Context, t *v1alpha1.Tenant) error
	DeleteTenant(ctx context.Context, name string) error

	ListModelDeployments(ctx context.Context) ([]v1alpha1.ModelDeployment, error)
	GetModelDeployment(ctx context.Context, ns, name string) (*v1alpha1.ModelDeployment, error)
	ApplyModelDeployment(ctx context.Context, md *v1alpha1.ModelDeployment) error
	DeleteModelDeployment(ctx context.Context, ns, name string) error

	ListKeys(ctx context.Context, tenant string) ([]v1alpha1.ApiKey, error)
	GetKey(ctx context.Context, tenant, name string) (*v1alpha1.ApiKey, error)
	// CreateKey creates the ApiKey (AlreadyExists when the name is taken) and
	// fills its UID.
	CreateKey(ctx context.Context, k *v1alpha1.ApiKey) error
	DeleteKey(ctx context.Context, tenant, name string) error
	// WaitOwnedKeySecret is the only read of a Secret: the value of the key
	// whose UID is owner, once its Secret ns/name is controlled by it.
	// product.ErrTimeout when it is not (absent, forbidden, of another key).
	WaitOwnedKeySecret(ctx context.Context, ns, name string, owner types.UID, timeout time.Duration) ([]byte, error)

	AddAllowedModels(ctx context.Context, tenant string, names ...string) ([]string, error)
	RemoveAllowedModels(ctx context.Context, tenant string, names ...string) ([]string, error)
}
