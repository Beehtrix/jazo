// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import {
  parseAllowedModels,
  validateAllowedModels,
  validateDisplayName,
  validateGpuQuota,
  validateTenantName,
  validateTokenQuota,
} from "./validation";

describe("validateTenantName", () => {
  it.each(["equipe-a", "a", "0", "a-b-c", "x".repeat(56), "equipe-c"])("accepts %s", (name) => {
    expect(validateTenantName(name)).toBeNull();
  });

  it.each([
    ["empty", ""],
    ["upper case", "A"],
    ["a slash", "a/b"],
    ["57 characters", "x".repeat(57)],
    ["a leading dash", "-a"],
    ["a trailing dash", "a-"],
    ["a dot", "a.b"],
    ["a space", "a b"],
    ["an accent", "équipe"],
  ])("refuses %s", (_what, name) => {
    const m = validateTenantName(name);
    expect(m).toMatch(/étiquette DNS/);
  });

  it("refuses the reserved platform-admins with its own message", () => {
    expect(validateTenantName("platform-admins")).toBe("Le nom « platform-admins » est réservé aux administrateurs de la plateforme.");
  });

  it("names the limit of 56 characters", () => {
    expect(validateTenantName("x".repeat(57))).toContain("56 caractères au plus");
  });
});

describe("validateTokenQuota", () => {
  it.each(["0", "1", "2000000", " 42 "])("accepts %s", (s) => {
    expect(validateTokenQuota(s)).toBeNull();
  });

  it.each(["", "-1", "1.5", "1e3", "abc", "1 000", "99999999999999999999"])("refuses %s", (s) => {
    expect(validateTokenQuota(s)).toBe("Le quota de jetons doit être un nombre entier positif ou nul.");
  });
});

describe("validateGpuQuota", () => {
  it.each(["", "0", "1", "0.5", "2", "500m"])("accepts %s", (s) => {
    expect(validateGpuQuota(s)).toBeNull();
  });

  it.each(["-1", "abc", "1,5", "0.5.1", "1Gi"])("refuses %s", (s) => {
    expect(validateGpuQuota(s)).toContain("quantité positive ou nulle");
  });
});

describe("validateDisplayName", () => {
  it("accepts 128 characters, accents included", () => {
    expect(validateDisplayName("É".repeat(128))).toBeNull();
  });

  it.each([
    ["129 characters", "a".repeat(129)],
    ["a control character", "a\u0007b"],
    ["a new line", "a\nb"],
    ["a bidirectional override", "‮gnp.exe"],
    ["a zero-width space", "a​b"],
  ])("refuses %s", (_what, s) => {
    expect(validateDisplayName(s)).toBe("Le nom affiché tient en 128 caractères au plus, sans caractère de contrôle ni de mise en forme.");
  });
});

describe("allowed models", () => {
  it("parses one name per line or separated by commas, without blanks", () => {
    expect(parseAllowedModels(" chat-default \n\nequipe-a/qwen2.5-0.5b-instruct, mistral-7b\n")).toEqual([
      "chat-default",
      "equipe-a/qwen2.5-0.5b-instruct",
      "mistral-7b",
    ]);
  });

  it("accepts an empty list at creation", () => {
    expect(validateAllowedModels([], { required: false })).toBeNull();
  });

  it("never accepts an empty list at modification", () => {
    expect(validateAllowedModels([], { required: true })).toBe(
      "Gardez au moins un modèle autorisé : une liste vide révoquerait toutes les clés du locataire.",
    );
  });

  it.each([
    ["a duplicate", ["chat-default", "chat-default"]],
    ["an invalid name", ["chat default"]],
    ["a tenant prefix that is not a DNS label", ["Equipe/x"]],
    ["65 names", Array.from({ length: 65 }, (_, i) => `m${i}`)],
  ])("refuses %s", (_what, list) => {
    expect(validateAllowedModels(list, { required: true })).not.toBeNull();
  });
});
