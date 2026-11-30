// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// What the tenant screens and the overview share: the types of the API for a
// tenant, and the words that describe one (one label per meaning).
import type { components, paths } from "@/api/schema";
import { formatInteger } from "@/lib/format";

export type Tenant = components["schemas"]["Tenant"];
export type TenantWrite = components["schemas"]["TenantWrite"];
export type TenantListAnswer = paths["/api/v1/tenants"]["get"]["responses"]["200"]["content"]["application/json"];

// NO_QUOTA: the tenant has no quota. The API says so with a token quota of 0
// (Tenant.tokenQuotaPerMonth: no monthly cap, the operator never blocks), an
// empty GPU quota (Tenant.gpuQuota: no ResourceQuota), and null in
// TenantMetrics (tokenQuota, gpuQuota) for the same two cases.
export const NO_QUOTA = "sans quota";

// NO_ALLOWED_MODELS: an empty allowedModels. The operator then refuses and
// revokes every key of the tenant (internal/operator/apikey/key.go): no key
// can be issued until a model is added.
export const NO_ALLOWED_MODELS = "Aucun modèle autorisé : aucune clé ne peut être émise pour ce locataire tant qu'un modèle n'est pas ajouté.";

// detailHref is the address of a tenant's page (a query string: the static
// export has no dynamic route, D33).
export function detailHref(name: string): string {
  return `/locataires/detail/?nom=${encodeURIComponent(name)}`;
}

export function readyText(t: Tenant): string {
  return t.ready ? "Prêt" : "En préparation";
}

// tokenQuotaText: the monthly token quota of a tenant, NO_QUOTA for 0.
export function tokenQuotaText(n: number): string {
  return n > 0 ? formatInteger(n) : NO_QUOTA;
}

// gpuQuotaText: the GPU quota of a tenant (a quantity), NO_QUOTA when empty.
export function gpuQuotaText(q: string): string {
  return q === "" ? NO_QUOTA : q;
}
