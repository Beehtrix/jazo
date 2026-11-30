// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

// verifyTenantDisplayName is the display name of the temporary tenant of
// jazo verify --full.
const verifyTenantDisplayName = "Recette jazo verify"

// newVerifySuffix draws the suffix of the temporary tenant of one run: six
// hexadecimal digits. A variable so tests know the name.
var newVerifySuffix = func() (string, error) {
	raw := make([]byte, 3)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// verifyProduct plays the product operations of jazo verify --full the way
// jazo tenant create, jazo key create, jazo key revoke and jazo tenant
// delete do, within the same delays and with the same explanations.
type verifyProduct struct {
	c *product.Client
	// err, when not nil, is why the cluster has no product client.
	err error
}

func (v verifyProduct) TenantNames(ctx context.Context) ([]string, error) {
	if v.err != nil {
		return nil, fmt.Errorf("connexion au cluster : %w", v.err)
	}
	tenants, err := v.c.ListTenants(ctx)
	if err != nil {
		return nil, notInstalled(err)
	}
	names := make([]string, len(tenants))
	for i := range tenants {
		names[i] = tenants[i].Name
	}
	return names, nil
}

// CreateTenant never adopts a tenant that exists: the round trip deletes
// what it created, and only that.
func (v verifyProduct) CreateTenant(ctx context.Context, name string, models []string, tokenQuota int64) error {
	if err := product.ValidTenantName(name); err != nil {
		return err
	}
	switch _, err := v.c.GetTenant(ctx, name); {
	case err == nil:
		return fmt.Errorf("le locataire %s existe déjà", name)
	case !apierrors.IsNotFound(err):
		return notInstalled(err)
	}
	tenant := &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.TenantSpec{DisplayName: verifyTenantDisplayName, TokenQuotaPerMonth: tokenQuota, AllowedModels: models},
	}
	if err := v.c.ApplyTenant(ctx, tenant); err != nil {
		return fmt.Errorf("application du locataire %s : %w", name, err)
	}
	got, err := v.c.WaitTenantReady(ctx, name, productTimeouts.TenantReady)
	if err != nil {
		var conds []metav1.Condition
		if got != nil {
			conds = got.Status.Conditions
		}
		return waitError(err, "le locataire n'est pas prêt", productTimeouts.TenantReady, conds)
	}
	return nil
}

func (v verifyProduct) CreateKey(ctx context.Context, tenant, name string) (string, error) {
	switch _, err := v.c.GetKey(ctx, tenant, name); {
	case err == nil:
		return "", fmt.Errorf("la clé %s existe déjà dans le locataire %s", name, tenant)
	case !apierrors.IsNotFound(err):
		return "", err
	}
	ns := product.TenantNamespace(tenant)
	key := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Spec: v1alpha1.ApiKeySpec{Name: name}}
	if err := v.c.ApplyKey(ctx, key); err != nil {
		return "", fmt.Errorf("application de la clé %s/%s : %w", ns, name, err)
	}
	value, err := v.c.WaitKeySecret(ctx, ns, product.KeySecretName(name), productTimeouts.KeySecret)
	if errors.Is(err, product.ErrTimeout) {
		return "", keyNotIssued(ctx, v.c, tenant, name)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(value)), nil
}

func (v verifyProduct) RevokeKey(ctx context.Context, tenant, name string) error {
	ns := product.TenantNamespace(tenant)
	if err := v.c.DeleteKey(ctx, tenant, name); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("révocation de la clé %s/%s : %w", ns, name, err)
	}
	obj := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
	if err := v.c.WaitGone(ctx, obj, productTimeouts.KeyGone); err != nil {
		return goneError(err, "la clé "+ns+"/"+name, productTimeouts.KeyGone, "jazo.ai/apikey")
	}
	return nil
}

func (v verifyProduct) DeleteTenant(ctx context.Context, name string) error {
	if v.err != nil {
		return fmt.Errorf("connexion au cluster : %w", v.err)
	}
	if err := v.c.DeleteTenant(ctx, name); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("suppression du locataire %s : %w", name, notInstalled(err))
	}
	obj := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := v.c.WaitGone(ctx, obj, productTimeouts.TenantGone); err != nil {
		return goneError(err, "le locataire "+name, productTimeouts.TenantGone, "jazo.ai/tenant")
	}
	return nil
}

// notInstalled replaces the API error of a cluster without the product CRDs.
func notInstalled(err error) error {
	if product.NotInstalled(err) {
		return errNotInstalled
	}
	return err
}
