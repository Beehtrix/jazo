// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page } from "@playwright/test";

// The tenant of jazo-api-dev whose display name is hostile (cmd/jazo-api-dev,
// hostileTenant): markup and script calling alert(), a bidirectional
// override, then 10 000 characters.
export const HOSTILE_TENANT = "hostile";
export const HOSTILE_SCRIPT = `<script>alert("xss")</script>`;
export const HOSTILE_PREFIX = `${HOSTILE_SCRIPT}<img src=x onerror="alert('xss')">`;

// watchDialogs records every dialog the page opens (alert, confirm, prompt)
// from now on, and dismisses it.
export function watchDialogs(page: Page): string[] {
  const seen: string[] = [];
  page.on("dialog", (d) => {
    seen.push(`${d.type()}: ${d.message()}`);
    void d.dismiss();
  });
  return seen;
}

// injectedElements counts the elements the hostile markup would make in main
// (none: it is text).
export async function injectedElements(page: Page): Promise<number> {
  return page.getByRole("main").locator("script, img, svg").count();
}
