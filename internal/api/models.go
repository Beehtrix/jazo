// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/product"
)

// Upper bounds the API puts on a request, against a typing mistake in the
// console (100000 replicas): replicas of an instance and whole GPUs per replica.
const (
	maxReplicas = 64
	maxGPUCount = 8
)

type catalogEntryResponse struct {
	Name            string `json:"name"`
	Runtime         string `json:"runtime"`
	Task            string `json:"task"`
	MinGPUMemoryGiB int    `json:"minGpuMemoryGiB"`
	License         string `json:"license"`
	Gated           bool   `json:"gated"`
}

func getCatalog(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		out := []catalogEntryResponse{}
		for _, e := range o.Catalog.Entries() { // sorted by name
			out = append(out, catalogEntryResponse{Name: e.Name, Runtime: e.Runtime, Task: e.Task,
				MinGPUMemoryGiB: e.MinGPUMemoryGiB, License: e.License, Gated: e.Gated})
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": out})
	}
}

type modelGPU struct {
	Fraction string `json:"fraction"`
	Count    int32  `json:"count"`
}

type modelReplicas struct {
	Min   int32 `json:"min"`
	Max   int32 `json:"max"`
	Ready int32 `json:"ready"`
}

// modelResponse is a model instance as the API shows it: explicit fields only.
type modelResponse struct {
	Name string `json:"name"`
	// Model is the catalogue entry; ServedName the name callers use.
	Model      string `json:"model"`
	ServedName string `json:"servedName"`
	// Tenant owns a dedicated instance; empty for a shared one.
	Tenant        string        `json:"tenant"`
	Shared        bool          `json:"shared"`
	Runtime       string        `json:"runtime"`
	GPU           modelGPU      `json:"gpu"`
	Aliases       []string      `json:"aliases"`
	Replicas      modelReplicas `json:"replicas"`
	Phase         string        `json:"phase"`
	AliasConflict bool          `json:"aliasConflict"`
	// Managed is true for an instance applied by the platform's own Flux: the
	// API refuses to delete it.
	Managed bool `json:"managed"`
}

func modelView(md *v1alpha1.ModelDeployment, cat catalog.Catalog) modelResponse {
	runtime := string(md.Spec.Runtime)
	if e, ok := cat.Get(md.Spec.Model); ok && runtime == "" {
		runtime = e.Runtime
	}
	a := md.Spec.Autoscaling
	_, managed := md.Labels[product.FluxKustomizationLabel]
	shared := md.Namespace == product.SharedNamespace
	tenant := ""
	if !shared {
		tenant = strings.TrimPrefix(md.Namespace, "tenant-")
	}
	return modelResponse{
		Name: md.Name, Model: md.Spec.Model, ServedName: product.ServedName(md),
		Tenant: tenant, Shared: shared,
		Runtime: runtime, GPU: modelGPU{Fraction: md.Spec.GPU.Fraction, Count: md.Spec.GPU.Count},
		Aliases:       append([]string{}, md.Spec.Aliases...),
		Replicas:      modelReplicas{Min: a.MinReplicas, Max: a.MaxReplicas, Ready: md.Status.ReadyReplicas},
		Phase:         md.Status.Phase,
		AliasConflict: meta.IsStatusConditionTrue(md.Status.Conditions, v1alpha1.ConditionAliasConflict),
		Managed:       managed,
	}
}

// namespaceOf is the namespace of the instances of tenant ("" = shared).
func namespaceOf(tenant string) string {
	if tenant == "" {
		return product.SharedNamespace
	}
	return product.TenantNamespace(tenant)
}

// listModels answers the instances of one namespace, sorted by name. For a
// tenant, the tenant must exist (404 otherwise, like the middleware's).
func listModels(o Options, tenant string, w http.ResponseWriter, r *http.Request) {
	ns := namespaceOf(tenant)
	mds, err := o.Product.ListModelDeployments(r.Context())
	if err != nil {
		backendError(w, o.Log, r, err)
		return
	}
	out := []modelResponse{}
	for i := range mds {
		if mds[i].Namespace == ns {
			out = append(out, modelView(&mds[i], o.Catalog))
		}
	}
	slices.SortFunc(out, func(a, b modelResponse) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

func listSharedModels(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { listModels(o, "", w, r) }
}

func listTenantModels(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := existingTenant(o, w, r)
		if !ok {
			return
		}
		listModels(o, t.Name, w, r)
	}
}

type modelCreateBody struct {
	Name        string `json:"name"`
	Model       string `json:"model"`
	GPUFraction string `json:"gpuFraction"`
	GPUCount    *int32 `json:"gpuCount"`
	MinReplicas *int32 `json:"minReplicas"`
	MaxReplicas *int32 `json:"maxReplicas"`
}

// createModel deploys a catalogue model: shared for tenant == "", dedicated
// to tenant otherwise. Same steps as `jazo model deploy`, without waiting for
// the model to be ready (the response carries its phase on the next read).
func createModel(o Options, tenant string, w http.ResponseWriter, r *http.Request) {
	var b modelCreateBody
	if !decodeBody(w, r, &b) {
		return
	}
	ce, ok := o.Catalog.Get(b.Model)
	switch {
	case !ok:
		invalid(w, "Modèle inconnu du catalogue.")
		return
	case ce.Gated:
		invalid(w, "Modèle à accès restreint : non déployable.")
		return
	case b.GPUFraction != "" && !product.ValidGPUFraction(b.GPUFraction):
		invalid(w, "La fraction de GPU doit être strictement entre 0 et 1, avec deux décimales au plus (par exemple « 0.5 »).")
		return
	case b.GPUCount != nil && (*b.GPUCount < 1 || *b.GPUCount > maxGPUCount):
		invalid(w, "Le nombre de GPU doit valoir entre 1 et 8.")
		return
	case b.MinReplicas != nil && *b.MinReplicas > maxReplicas, b.MaxReplicas != nil && *b.MaxReplicas > maxReplicas:
		invalid(w, "Le nombre de réplicas ne peut pas dépasser 64.")
		return
	}
	// The instance name, given or taken from the catalogue entry, must be a
	// DNS label; the sentence is fixed (no validator text, no echoed value).
	name := b.Name
	if name == "" {
		name = product.DefaultDeploymentName(b.Model)
	}
	if product.ValidDeploymentName(name) != nil {
		invalid(w, "Le nom de l'instance doit être une étiquette DNS (lettres minuscules, chiffres et tirets, 63 caractères au plus) ; précisez « name ».")
		return
	}
	req := product.DeployRequest{Name: b.Name, Model: b.Model, Tenant: tenant, Shared: tenant == "",
		GPUFraction: b.GPUFraction, MinReplicas: 1}
	if b.GPUCount != nil {
		req.GPUCount = *b.GPUCount
	}
	if b.MinReplicas != nil {
		req.MinReplicas = *b.MinReplicas
	}
	req.MaxReplicas = req.MinReplicas
	if b.MaxReplicas != nil {
		req.MaxReplicas = *b.MaxReplicas
	}
	md, err := product.BuildModelDeployment(req, o.Catalog)
	if inv := (*product.InvalidError)(nil); errors.As(err, &inv) {
		invalid(w, "Déploiement refusé : "+inv.Msg+".")
		return
	}
	if err != nil {
		backendError(w, o.Log, r, err)
		return
	}

	ctx := r.Context()
	owner := tenant
	var ownerTenant *v1alpha1.Tenant
	if tenant != "" {
		var ok bool
		if ownerTenant, ok = existingTenant(o, w, r); !ok {
			return
		}
	} else {
		owner = product.DefaultTenant
		var err error
		if ownerTenant, err = o.Product.GetTenant(ctx, owner); apierrors.IsNotFound(err) {
			WriteError(w, http.StatusConflict, CodeConflict, "Le locataire default, propriétaire des modèles partagés, est absent.")
			return
		} else if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
	}
	if !ensureReady(w, ownerTenant) {
		return
	}
	switch _, err := o.Product.GetModelDeployment(ctx, md.Namespace, md.Name); {
	case err == nil:
		WriteError(w, http.StatusConflict, CodeConflict, "Une instance de ce nom existe déjà.")
		return
	case !apierrors.IsNotFound(err):
		backendError(w, o.Log, r, err)
		return
	}
	if err := product.CheckNamesFree(ctx, o.Product, md); err != nil {
		backendError(w, o.Log, r, err)
		return
	}
	if err := o.Product.ApplyModelDeployment(ctx, md); err != nil {
		backendError(w, o.Log, r, err)
		return
	}
	logWrite(o, r, actionModelCreate, tenant, md.Name)
	// Like the CLI, the names the instance serves are added to the allowed
	// models of its owner. The model is applied by now: a failure here is
	// reported, not turned into an error that invites a retry (409).
	warnings := []string{}
	if _, err := o.Product.AddAllowedModels(ctx, owner, product.DeclaredNames(md)...); err != nil {
		o.Log.Warn("allowed models not updated after deploy", "method", r.Method, "path", r.URL.Path, "error", err)
		warnings = append(warnings, "Le modèle est déployé, mais les modèles autorisés du locataire n'ont pas pu être mis à jour : ajoutez-le avec PATCH /tenants/"+owner+".")
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"model":      modelView(md, o.Catalog),
		"warnings":   warnings,
		"equivalent": equivModelDeploy(b.Model, md.Name, tenant, req.GPUFraction, req.GPUCount, req.MinReplicas, req.MaxReplicas),
	})
}

func createSharedModel(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { createModel(o, "", w, r) }
}

func createTenantModel(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := pathTenant(w, r)
		if !ok {
			return
		}
		createModel(o, name, w, r)
	}
}

// deleteModel deletes an instance, like `jazo model delete` (without --force:
// an instance managed by the platform's Flux is refused), then prunes the
// allowed models of its owner. It does not wait for the deletion.
func deleteModel(o Options, tenant string, w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if product.ValidDeploymentName(name) != nil {
		writeNotFound(w)
		return
	}
	ctx := r.Context()
	if tenant != "" {
		if _, ok := existingTenant(o, w, r); !ok {
			return
		}
	}
	ns := namespaceOf(tenant)
	md, err := o.Product.GetModelDeployment(ctx, ns, name)
	if err != nil {
		backendError(w, o.Log, r, err)
		return
	}
	if _, managed := md.Labels[product.FluxKustomizationLabel]; managed {
		WriteError(w, http.StatusConflict, CodeConflict, "Ce modèle est géré par la plateforme (Flux) : il ne peut pas être supprimé par l'API.")
		return
	}
	if err := o.Product.DeleteModelDeployment(ctx, ns, name); err != nil {
		backendError(w, o.Log, r, err)
		return
	}
	logWrite(o, r, actionModelDelete, tenant, name)
	pruned, err := product.PruneAllowedModels(ctx, o.Product, md)
	warnings := []string{}
	if err != nil {
		o.Log.Warn("allowed models not pruned after delete", "method", r.Method, "path", r.URL.Path, "error", err)
		warnings = append(warnings, "Le modèle est supprimé, mais les modèles autorisés du locataire n'ont pas pu être mis à jour.")
	}
	if len(pruned.Kept) > 0 {
		warnings = append(warnings, "Les modèles autorisés du locataire ont été conservés : c'étaient les derniers.")
	}
	removed := pruned.Removed
	if removed == nil {
		removed = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "allowedModelsRemoved": removed, "warnings": warnings,
		"equivalent": equivModelDelete(name, tenant),
	})
}

func deleteSharedModel(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { deleteModel(o, "", w, r) }
}

func deleteTenantModel(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := pathTenant(w, r)
		if !ok {
			return
		}
		deleteModel(o, name, w, r)
	}
}
