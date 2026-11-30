// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/product"
)

const (
	maxDisplayNameRunes = 128
	maxAllowedModels    = 64
)

// errPlatformManaged stops the read-change-write of a PATCH on a Tenant that
// the platform's Flux applies: the change would only last until the next
// reconciliation.
var errPlatformManaged = errors.New("tenant managed by the platform")

type tenantUsage struct {
	Month  string `json:"month"`
	Tokens int64  `json:"tokens"`
}

// tenantResponse is the tenant as the API shows it: explicit fields only
// (never the Custom Resource, whose metadata and status carry internals).
type tenantResponse struct {
	Name               string      `json:"name"`
	DisplayName        string      `json:"displayName"`
	GPUQuota           string      `json:"gpuQuota"`
	TokenQuotaPerMonth int64       `json:"tokenQuotaPerMonth"`
	AllowedModels      []string    `json:"allowedModels"`
	Ready              bool        `json:"ready"`
	QuotaExceeded      bool        `json:"quotaExceeded"`
	Usage              tenantUsage `json:"usage"`
}

func tenantView(t *v1alpha1.Tenant) tenantResponse {
	gpu := ""
	if !t.Spec.GPUQuota.IsZero() {
		gpu = t.Spec.GPUQuota.String()
	}
	return tenantResponse{
		Name: t.Name, DisplayName: t.Spec.DisplayName, GPUQuota: gpu,
		TokenQuotaPerMonth: t.Spec.TokenQuotaPerMonth,
		AllowedModels:      append([]string{}, t.Spec.AllowedModels...),
		Ready:              meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionReady),
		QuotaExceeded:      meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionQuotaExceeded),
		Usage:              tenantUsage{Month: t.Status.Usage.Month, Tokens: t.Status.Usage.Tokens},
	}
}

// pathTenant returns the {tenant} of the request when it can be a tenant
// name; otherwise it answers 404 (a name that cannot exist is not found) and
// reports false. No backend call has been made.
func pathTenant(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("tenant")
	if product.ValidTenantName(name) != nil {
		writeNotFound(w)
		return "", false
	}
	return name, true
}

// existingTenant reads the tenant of the path: a tenant whose object does not
// exist (a platform administrator's typo, a group that outlived its tenant)
// gets the same 404 as one the caller may not see.
func existingTenant(o Options, w http.ResponseWriter, r *http.Request) (*v1alpha1.Tenant, bool) {
	name, ok := pathTenant(w, r)
	if !ok {
		return nil, false
	}
	t, err := o.Product.GetTenant(r.Context(), name)
	if err != nil {
		backendError(w, o.Log, r, err)
		return nil, false
	}
	return t, true
}

// ensureReady answers 409 when the operator has not made the tenant ready
// yet (its namespace may not exist: an apply there would fail with a
// misleading 404). It reports whether the tenant is ready.
func ensureReady(w http.ResponseWriter, t *v1alpha1.Tenant) bool {
	if meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionReady) {
		return true
	}
	WriteError(w, http.StatusConflict, CodeConflict, "Le locataire n'est pas encore prêt.")
	return false
}

func listTenants(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.IdentityFrom(r.Context())
		all, err := o.Product.ListTenants(r.Context())
		if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		// The route's gate only says the caller has a role somewhere: what it
		// may see is its own tenants, unless it administers the platform.
		own := map[string]bool{}
		for _, n := range id.Tenants() {
			own[n] = true
		}
		out := []tenantResponse{}
		for i := range all {
			if id.PlatformAdmin || own[all[i].Name] {
				out = append(out, tenantView(&all[i]))
			}
		}
		slices.SortFunc(out, func(a, b tenantResponse) int { return strings.Compare(a.Name, b.Name) })
		writeJSON(w, http.StatusOK, map[string]any{"tenants": out})
	}
}

func getTenant(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := existingTenant(o, w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tenant": tenantView(t)})
	}
}

type tenantCreateBody struct {
	Name               string   `json:"name"`
	DisplayName        string   `json:"displayName"`
	GPUQuota           string   `json:"gpuQuota"`
	TokenQuotaPerMonth int64    `json:"tokenQuotaPerMonth"`
	AllowedModels      []string `json:"allowedModels"`
}

// checkDisplayName, checkGPUQuota, checkTokenQuota and checkAllowedModels
// return the French sentence of the 400, or "" when the value is acceptable.
func checkDisplayName(s string) string {
	// Control (Cc) and format (Cf) characters: U+202E or U+2066 would make the
	// displayed command differ from what it runs.
	hidden := func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }
	if utf8.RuneCountInString(s) > maxDisplayNameRunes || strings.ContainsFunc(s, hidden) {
		return "Le nom affiché doit tenir en 128 caractères au plus, sans caractère de contrôle ni de mise en forme."
	}
	return ""
}

func checkGPUQuota(s string) (resource.Quantity, string) {
	q, err := resource.ParseQuantity(s)
	if err != nil || q.Sign() < 0 {
		return q, "Le quota de GPU doit être une quantité positive ou nulle, par exemple « 1 » ou « 0.5 »."
	}
	return q, ""
}

func checkTokenQuota(n int64) string {
	if n < 0 {
		return "Le quota de jetons par mois ne peut pas être négatif."
	}
	return ""
}

func checkAllowedModels(names []string) string {
	if len(names) > maxAllowedModels {
		return "Trop de modèles autorisés (64 au plus)."
	}
	for i, n := range names {
		if product.ValidServedModelName(n) != nil || slices.Contains(names[:i], n) {
			return "Les modèles autorisés doivent être des noms de modèles valides, sans doublon."
		}
	}
	return ""
}

func createTenant(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b tenantCreateBody
		if !decodeBody(w, r, &b) {
			return
		}
		if product.ValidTenantName(b.Name) != nil {
			invalid(w, "Le nom du locataire doit être une étiquette DNS de 56 caractères au plus (lettres minuscules, chiffres et tirets), et différent de « platform-admins ».")
			return
		}
		spec := v1alpha1.TenantSpec{DisplayName: b.DisplayName, TokenQuotaPerMonth: b.TokenQuotaPerMonth, AllowedModels: b.AllowedModels}
		if m := checkDisplayName(b.DisplayName); m != "" {
			invalid(w, m)
			return
		}
		if m := checkTokenQuota(b.TokenQuotaPerMonth); m != "" {
			invalid(w, m)
			return
		}
		if b.GPUQuota != "" {
			q, m := checkGPUQuota(b.GPUQuota)
			if m != "" {
				invalid(w, m)
				return
			}
			spec.GPUQuota = q
		}
		if m := checkAllowedModels(b.AllowedModels); m != "" {
			invalid(w, m)
			return
		}
		ctx := r.Context()
		// Create, never apply: an existing tenant (even one created a moment ago
		// by another caller) is AlreadyExists, a 409, and is never overwritten.
		t := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: b.Name}, Spec: spec}
		if err := o.Product.CreateTenant(ctx, t); err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		logWrite(o, r, actionTenantCreate, "", b.Name)
		// The operator makes the tenant ready afterwards: the response says what
		// was asked, and `ready` tells when it is done.
		writeJSON(w, http.StatusCreated, map[string]any{"tenant": tenantView(t), "equivalent": equivTenantCreate(b)})
	}
}

type tenantPatchBody struct {
	DisplayName        *string   `json:"displayName"`
	GPUQuota           *string   `json:"gpuQuota"`
	TokenQuotaPerMonth *int64    `json:"tokenQuotaPerMonth"`
	AllowedModels      *[]string `json:"allowedModels"`
}

func patchTenant(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := pathTenant(w, r)
		if !ok {
			return
		}
		var b tenantPatchBody
		if !decodeBody(w, r, &b) {
			return
		}
		if b.DisplayName == nil && b.GPUQuota == nil && b.TokenQuotaPerMonth == nil && b.AllowedModels == nil {
			invalid(w, "Aucun champ à modifier : displayName, gpuQuota, tokenQuotaPerMonth ou allowedModels.")
			return
		}
		var gpu resource.Quantity
		if b.DisplayName != nil {
			if m := checkDisplayName(*b.DisplayName); m != "" {
				invalid(w, m)
				return
			}
		}
		if b.GPUQuota != nil {
			q, m := checkGPUQuota(*b.GPUQuota)
			if m != "" {
				invalid(w, m)
				return
			}
			gpu = q
		}
		if b.TokenQuotaPerMonth != nil {
			if m := checkTokenQuota(*b.TokenQuotaPerMonth); m != "" {
				invalid(w, m)
				return
			}
		}
		if b.AllowedModels != nil {
			if len(*b.AllowedModels) == 0 {
				// product.ErrLastAllowedModels applies here too: an empty list would
				// revoke every key of the tenant.
				invalid(w, "Un locataire garde au moins un modèle autorisé : retirer le dernier révoquerait toutes ses clés.")
				return
			}
			if m := checkAllowedModels(*b.AllowedModels); m != "" {
				invalid(w, m)
				return
			}
		}
		// Read, change, write with the resourceVersion as precondition: a
		// concurrent change makes the write fail with Conflict and the whole
		// step is retried on the fresh object (a few times, then 409).
		ctx := r.Context()
		var updated *v1alpha1.Tenant
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			t, err := o.Product.GetTenant(ctx, name)
			if err != nil {
				return err
			}
			if _, flux := t.Labels[product.FluxKustomizationLabel]; flux {
				return errPlatformManaged
			}
			spec := t.Spec
			if b.DisplayName != nil {
				spec.DisplayName = *b.DisplayName
			}
			if b.GPUQuota != nil {
				spec.GPUQuota = gpu
			}
			if b.TokenQuotaPerMonth != nil {
				spec.TokenQuotaPerMonth = *b.TokenQuotaPerMonth
			}
			if b.AllowedModels != nil {
				spec.AllowedModels = slices.Clone(*b.AllowedModels)
			}
			next := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name, ResourceVersion: t.ResourceVersion}, Spec: spec}
			if err := o.Product.ApplyTenant(ctx, next); err != nil {
				return err
			}
			next.Status = t.Status
			updated = next
			return nil
		})
		if errors.Is(err, errPlatformManaged) {
			WriteError(w, http.StatusConflict, CodeConflict, "Ce locataire est géré par la plateforme (Flux) : il ne peut pas être modifié par l'API.")
			return
		}
		if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		logWrite(o, r, actionTenantPatch, "", name)
		// The CLI has no command that changes a tenant: no equivalent.
		writeJSON(w, http.StatusOK, map[string]any{"tenant": tenantView(updated), "equivalent": Equivalent{}})
	}
}

type tenantDeleteBody struct {
	Confirm string `json:"confirm"`
}

func deleteTenant(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := pathTenant(w, r)
		if !ok {
			return
		}
		var b tenantDeleteBody
		if !decodeBody(w, r, &b) {
			return
		}
		if b.Confirm != name {
			invalid(w, "La confirmation doit reprendre exactement le nom du locataire : {\"confirm\":\"<nom>\"}.")
			return
		}
		if product.ProtectedTenant(name) {
			WriteError(w, http.StatusConflict, CodeConflict, "Ce locataire est nécessaire à la plateforme (clé d'administration ou interface de chat) : il ne peut pas être supprimé par l'API.")
			return
		}
		ctx := r.Context()
		t, err := o.Product.GetTenant(ctx, name)
		if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		if _, flux := t.Labels[product.FluxKustomizationLabel]; flux {
			WriteError(w, http.StatusConflict, CodeConflict, "Ce locataire est géré par la plateforme (Flux) : il ne peut pas être supprimé par l'API.")
			return
		}
		// Like `jazo tenant delete`: delete the Tenant, the operator finalizer
		// removes its namespace, keys and models. The API does not wait for it.
		if err := o.Product.DeleteTenant(ctx, name); err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		logWrite(o, r, actionTenantDelete, "", name)
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "equivalent": equivTenantDelete(name)})
	}
}
