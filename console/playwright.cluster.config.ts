// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { defineConfig, devices } from "@playwright/test";

// The demonstration journey of the console against the cluster of make e2e
// (D41), started by the step c10_console_browser of test/e2e only, never by
// make test-console (playwright.config.ts, folder e2e). No server is
// started: the console, Keycloak and Grafana are those of the cluster. The
// passwords come from the environment: no trace, video or screenshot (a
// trace or a picture of the sign-in page of Keycloak would keep them), the
// plain list reporter. A failure writes error-context.md into the results
// folder, which c10_console_browser removes before and after the run.
// Chromium comes from .tools/ms-playwright (make console-browsers).

// No snapshot of the page taken when a failed test closes its context. This
// does not cover the ARIA snapshot a failed assertion on a locator writes
// into error-context.md: the journey makes none while a page holds a secret
// (e2e-cluster/fixtures.ts). Set here, before the workers start (they
// inherit it), as well as by the step c10_console_browser.
process.env.PLAYWRIGHT_NO_COPY_PROMPT = "1";

export default defineConfig({
  testDir: "e2e-cluster",
  fullyParallel: false,
  workers: 1,
  forbidOnly: true,
  retries: 0,
  reporter: "list",
  outputDir: "test-results-cluster",
  timeout: 20 * 60_000,
  expect: { timeout: 15_000 },
  use: {
    // The certificate of the local profile is not a public one.
    ignoreHTTPSErrors: true,
    locale: "fr-FR",
    timezoneId: "Europe/Paris",
    trace: "off",
    video: "off",
    screenshot: "off",
    actionTimeout: 30_000,
    navigationTimeout: 60_000,
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 720 } } }],
});
