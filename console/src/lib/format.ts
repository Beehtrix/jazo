// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Dates, numbers and amounts in fr-FR (Global Constraints of J3c).

const dateTime = new Intl.DateTimeFormat("fr-FR", { dateStyle: "short", timeStyle: "medium" });
const integer = new Intl.NumberFormat("fr-FR", { maximumFractionDigits: 0 });
const decimal = new Intl.NumberFormat("fr-FR", { maximumFractionDigits: 2 });

// formatDateTime shows an RFC 3339 date; the text as is when it is not one.
export function formatDateTime(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : dateTime.format(d);
}

export function formatInteger(n: number): string {
  return integer.format(n);
}

export function formatDecimal(n: number): string {
  return decimal.format(n);
}

// formatAmount shows an amount in the currency the API returns (ISO 4217);
// the number and the code as they are when the code is not a currency.
export function formatAmount(amount: number, currency: string): string {
  try {
    return new Intl.NumberFormat("fr-FR", { style: "currency", currency }).format(amount);
  } catch {
    return `${decimal.format(amount)} ${currency}`;
  }
}

// formatPercent writes a whole percentage, a narrow no-break space (U+202F)
// before « % » as French typography wants.
export function formatPercent(n: number): string {
  return `${integer.format(n)}\u202f%`;
}
