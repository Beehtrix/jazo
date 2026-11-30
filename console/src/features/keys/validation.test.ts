// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { validateKeyName } from "./validation";

// The rules of product.ValidKeyName (internal/product/names.go): a DNS label
// whose Secret <name>-apikey is a DNS label too (56 characters at most), not
// ending in -apikey.
describe("validateKeyName", () => {
  it.each(["app-web", "a", "ci2", "x".repeat(56)])("accepts %s", (name) => {
    expect(validateKeyName(name)).toBeNull();
  });

  it.each(["", "App", "-a", "a-", "a_b", "a.b", "é", "x".repeat(57), "a b", "<script>"])("refuses %j", (name) => {
    expect(validateKeyName(name)).toMatch(/^Le nom de la clé doit être une étiquette DNS de 56 caractères au plus/);
  });

  it("refuses the -apikey suffix, reserved to the Secrets of the keys", () => {
    expect(validateKeyName("app-apikey")).toBe("Le nom de la clé ne peut pas se terminer par « -apikey » : ce suffixe est réservé.");
    expect(validateKeyName("apikey")).toBeNull();
    expect(validateKeyName("app-apikeys")).toBeNull();
  });
});
