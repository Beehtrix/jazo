// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The checks of the tenant form, made before any call: the same rules as
// jazo-api (internal/product/names.go, internal/api/tenants.go), the API
// remaining the authority. Each returns the French sentence to show, or null.

// MAX_TENANT_NAME: the namespace tenant-<name> is a DNS label of 63
// characters at most.
export const MAX_TENANT_NAME = 56;
export const RESERVED_TENANT_NAME = "platform-admins";
const MAX_DISPLAY_NAME = 128;
const MAX_ALLOWED_MODELS = 64;
const MAX_SERVED_NAME = 127;

const dnsLabel = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const servedName = /^([a-z0-9]([-a-z0-9]*[a-z0-9])?\/)?[A-Za-z0-9][A-Za-z0-9._-]*$/;

// validateDNSLabel checks a name of at most max characters, made of lower
// case letters, digits and dashes, neither starting nor ending with a dash;
// what names the value in the message (« Le nom du locataire »).
export function validateDNSLabel(s: string, max: number, what: string): string | null {
  if (s.length > max || !dnsLabel.test(s)) {
    return `${what} doit être une étiquette DNS de ${max} caractères au plus : lettres minuscules, chiffres et tirets, sans tiret au début ni à la fin.`;
  }
  return null;
}

export function validateTenantName(s: string): string | null {
  if (s === RESERVED_TENANT_NAME) {
    return `Le nom « ${RESERVED_TENANT_NAME} » est réservé aux administrateurs de la plateforme.`;
  }
  return validateDNSLabel(s, MAX_TENANT_NAME, "Le nom du locataire");
}

// validateTokenQuota: a whole number, positive or zero (0: unlimited).
export function validateTokenQuota(s: string): string | null {
  const t = s.trim();
  if (!/^\d+$/.test(t) || !Number.isSafeInteger(Number(t))) {
    return "Le quota de jetons doit être un nombre entier positif ou nul.";
  }
  return null;
}

export function parseTokenQuota(s: string): number {
  return Number(s.trim());
}

// validateGpuQuota: empty (no quota), a decimal number (« 1 », « 0.5 ») or
// thousandths (« 500m »), as the Kubernetes quantities the API accepts.
export function validateGpuQuota(s: string): string | null {
  const t = s.trim();
  if (t === "" || /^\d+(\.\d+)?$/.test(t) || /^\d+m$/.test(t)) {
    return null;
  }
  return "Le quota de GPU doit être une quantité positive ou nulle, par exemple « 1 », « 0.5 » ou « 500m ».";
}

// validateDisplayName: 128 characters at most, without a control (Cc) or
// format (Cf) character, which would hide what the name says.
export function validateDisplayName(s: string): string | null {
  if (Array.from(s).length > MAX_DISPLAY_NAME || /[\p{Cc}\p{Cf}]/u.test(s)) {
    return "Le nom affiché tient en 128 caractères au plus, sans caractère de contrôle ni de mise en forme.";
  }
  return null;
}

// parseAllowedModels reads one name per line (or separated by commas).
export function parseAllowedModels(s: string): string[] {
  return s
    .split(/[\n,]/)
    .map((x) => x.trim())
    .filter((x) => x !== "");
}

// validateAllowedModels: required at modification. An empty list revokes
// every key of the tenant: a LiteLLM key without models reaches every model,
// so the operator refuses to keep or issue any key for a tenant that allows
// none (internal/operator/apikey/key.go).
export function validateAllowedModels(names: string[], { required }: { required: boolean }): string | null {
  if (required && names.length === 0) {
    return "Gardez au moins un modèle autorisé : une liste vide révoquerait toutes les clés du locataire.";
  }
  if (names.length > MAX_ALLOWED_MODELS) {
    return `Trop de modèles autorisés (${MAX_ALLOWED_MODELS} au plus).`;
  }
  for (const [i, n] of names.entries()) {
    if (n.length > MAX_SERVED_NAME || !servedName.test(n)) {
      return `Nom de modèle invalide : « ${n} ».`;
    }
    if (names.indexOf(n) !== i) {
      return `Modèle en double : « ${n} ».`;
    }
  }
  return null;
}
