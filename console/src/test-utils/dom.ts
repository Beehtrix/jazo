// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// documentHolds reports whether s is anywhere in the document: its text, an
// attribute of any element, or the value of a form control. Not shipped:
// imported by tests only.
export function documentHolds(s: string): boolean {
  if ((document.documentElement.textContent ?? "").includes(s)) {
    return true;
  }
  for (const el of Array.from(document.querySelectorAll("*"))) {
    if (Array.from(el.attributes).some((a) => a.value.includes(s))) {
      return true;
    }
    if ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && el.value.includes(s)) {
      return true;
    }
  }
  return false;
}
