// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

// Manifests of the product resources the installer applies, and the shared
// model names read from the staged platform-core tree.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"jazo.ai/platform/api/v1alpha1"
)

// sharedModels returns the sorted, deduplicated served names (model and
// aliases) of the ModelDeployments of models/<profile> in namespace
// jazo-models. Dedicated instances (tenant namespaces) are left out.
func sharedModels(tree fs.FS, profile string) ([]string, error) {
	dir := path.Join("models", profile)
	files, err := fs.Glob(tree, dir+"/*.yaml")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range files {
		data, err := fs.ReadFile(tree, f)
		if err != nil {
			return nil, err
		}
		for i, doc := range bytes.Split(append([]byte("\n"), data...), []byte("\n---")) {
			if len(bytes.TrimSpace(doc)) == 0 {
				continue
			}
			var md v1alpha1.ModelDeployment
			if err := yaml.Unmarshal(doc, &md); err != nil {
				return nil, fmt.Errorf("%s : document %d : %w", f, i+1, err)
			}
			if md.Kind != "ModelDeployment" || md.Namespace != modelsNamespace || md.Spec.Model == "" {
				continue
			}
			names = append(names, md.Spec.Model)
			names = append(names, md.Spec.Aliases...)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("aucun ModelDeployment partagé (espace %s) dans platform-core/%s : le locataire %s n'aurait aucun modèle",
			modelsNamespace, dir, defaultTenant)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// tenantManifest renders the default Tenant. tokenQuotaPerMonth 0 (no
// quota) is omitted from the YAML, as is a zero gpuQuota: the installer
// does not take ownership of fields it leaves at their default.
func tenantManifest(p tenantPlan) ([]byte, error) {
	return manifest(&v1alpha1.Tenant{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant"},
		ObjectMeta: tenantMeta(defaultTenant, p),
		Spec: v1alpha1.TenantSpec{
			DisplayName:        tenantDisplayName,
			TokenQuotaPerMonth: 0,
			AllowedModels:      p.models,
		},
	})
}

// tenantMeta is the metadata of a Tenant written by the installer: the
// annotation of the shared models offered, and the resourceVersion read (the
// optimistic lock of applyTenant; omitted for a Tenant not yet created).
func tenantMeta(name string, p tenantPlan) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:            name,
		Annotations:     map[string]string{sharedModelsOfferedAnnotation: strings.Join(p.offered, ",")},
		ResourceVersion: p.resourceVersion,
	}
}

// chatTenantManifest renders the Tenant of the chat interface: the shared
// models (the chat lists them without the embeddings, which its RAG calls),
// no token quota, spec.chat.enabled.
func chatTenantManifest(p tenantPlan) ([]byte, error) {
	return manifest(&v1alpha1.Tenant{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant"},
		ObjectMeta: tenantMeta(chatTenant, p),
		Spec: v1alpha1.TenantSpec{
			DisplayName:   chatTenantDisplayName,
			AllowedModels: p.models,
			Chat:          &v1alpha1.TenantChat{Enabled: true},
		},
	})
}

// apiKeyManifest renders the admin ApiKey; without spec.models it gets the
// tenant's allowedModels.
func apiKeyManifest() ([]byte, error) {
	return manifest(&v1alpha1.ApiKey{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "ApiKey"},
		ObjectMeta: metav1.ObjectMeta{Namespace: tenantNamespace(defaultTenant), Name: adminKeyName},
		Spec:       v1alpha1.ApiKeySpec{Name: adminKeyName},
	})
}

// manifest renders a typed object as YAML for server-side apply, without
// the fields a typed struct always carries: status, a null
// creationTimestamp and a zero gpuQuota.
func manifest(obj any) ([]byte, error) {
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	delete(m, "status")
	if md, ok := m["metadata"].(map[string]any); ok {
		delete(md, "creationTimestamp")
	}
	if spec, ok := m["spec"].(map[string]any); ok && strings.TrimSpace(fmt.Sprint(spec["gpuQuota"])) == "0" {
		delete(spec, "gpuQuota")
	}
	return yaml.Marshal(m)
}
