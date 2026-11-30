// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { defineConfig, devices } from "@playwright/test";

import { CONSOLE_ORIGIN, DEV_SERVER_ARGS } from "./e2e/fixtures";

// Browser tests of the console (D41): Chromium only, one worker (the tests
// share the state of one jazo-api-dev, reset by resetBackend), against the
// development server on fakes that Playwright starts and stops itself. Local
// only, never in the CI. Browsers come from .tools/ms-playwright
// (make console-browsers).
export default defineConfig({
  testDir: "e2e",
  fullyParallel: false,
  workers: 1,
  forbidOnly: true,
  retries: 0,
  reporter: "list",
  outputDir: "test-results",
  timeout: 30_000,
  use: {
    baseURL: CONSOLE_ORIGIN,
    // The fake issuer serves HTTPS with a certificate made at start.
    ignoreHTTPSErrors: true,
    locale: "fr-FR",
    timezoneId: "Europe/Paris",
    trace: "retain-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 720 } } }],
  webServer: {
    // From the root of the repository: the issuer certificate is kept in
    // .tools/jazo-api-dev there.
    cwd: "..",
    command: `./bin/jazo-api-dev ${DEV_SERVER_ARGS.join(" ")}`,
    url: `${CONSOLE_ORIGIN}/healthz`,
    // A server already on the port would be an unknown state: fail instead.
    reuseExistingServer: false,
    timeout: 30_000,
    stdout: "ignore",
    stderr: "pipe",
    gracefulShutdown: { signal: "SIGTERM", timeout: 5_000 },
  },
});
