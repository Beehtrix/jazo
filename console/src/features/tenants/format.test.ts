// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { detailHref, gpuQuotaText, NO_ALLOWED_MODELS, NO_QUOTA, tokenQuotaText } from "./format";

describe("tenant format", () => {
  it("says « sans quota » for a token quota of 0 and an empty GPU quota", () => {
    expect(NO_QUOTA).toBe("sans quota");
    expect(tokenQuotaText(0)).toBe(NO_QUOTA);
    expect(tokenQuotaText(2_000_000).replace(/\s/g, " ")).toBe("2 000 000");
    expect(gpuQuotaText("")).toBe(NO_QUOTA);
    expect(gpuQuotaText("500m")).toBe("500m");
  });

  it("says that no key can be issued without an allowed model", () => {
    expect(NO_ALLOWED_MODELS).toContain("aucune clé ne peut être émise");
  });

  it("builds the address of the detail with the trailing slash", () => {
    expect(detailHref("equipe-a")).toBe("/locataires/detail/?nom=equipe-a");
  });
});
