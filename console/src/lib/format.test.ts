// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { formatAmount, formatDateTime, formatDecimal, formatInteger, formatPercent } from "./format";

// Narrow no-break spaces (U+202F) and no-break spaces (U+00A0) of fr-FR.
const plain = (s: string) => s.replace(/[  ]/g, " ");

describe("format", () => {
  it("writes numbers and amounts in fr-FR, in the currency given", () => {
    expect(plain(formatInteger(1234567))).toBe("1 234 567");
    expect(plain(formatDecimal(0.5))).toBe("0,5");
    expect(plain(formatAmount(12.5, "EUR"))).toBe("12,50 €");
    expect(plain(formatAmount(3, "USD"))).toBe("3,00 $US");
    expect(plain(formatAmount(3, "pas une devise"))).toBe("3 pas une devise");
  });

  it("writes a date in fr-FR, and leaves a text that is not one as is", () => {
    expect(formatDateTime("2026-11-15T10:20:30Z")).toMatch(/^15\/11\/2026 \d{2}:20:30$/);
    expect(formatDateTime("<script>")).toBe("<script>");
  });

  it("writes a percentage with a narrow no-break space before « % »", () => {
    expect(formatPercent(37)).toBe("37\u202f%");
    expect(formatPercent(100)).toBe("100\u202f%");
  });
});
