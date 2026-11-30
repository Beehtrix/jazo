// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The check of a key name, made before any call: the rules of jazo-api
// (product.ValidKeyName, internal/product/names.go), the API remaining the
// authority. Returns the French sentence to show, or null.
import { validateDNSLabel } from "@/features/tenants/validation";

// MAX_KEY_NAME: the Secret <name>-apikey of a key is a DNS label of 63
// characters at most.
export const MAX_KEY_NAME = 56;
const KEY_SECRET_SUFFIX = "-apikey";

export function validateKeyName(s: string): string | null {
  if (s.endsWith(KEY_SECRET_SUFFIX)) {
    return `Le nom de la clé ne peut pas se terminer par « ${KEY_SECRET_SUFFIX} » : ce suffixe est réservé.`;
  }
  return validateDNSLabel(s, MAX_KEY_NAME, "Le nom de la clé");
}
