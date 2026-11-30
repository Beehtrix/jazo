// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { test as base, expect, request, type Page } from "@playwright/test";

export { expect };

// Addresses of jazo-api-dev (cmd/jazo-api-dev), started by playwright.config.ts.
export const CONSOLE_ORIGIN = "http://127.0.0.1:8787";
export const ISSUER_ORIGIN = "https://127.0.0.1:8788";
export const DEV_SERVER_ARGS = [
  "--bind-address=127.0.0.1:8787",
  "--issuer-address=127.0.0.1:8788",
  "--token-lifetime=5m",
];

// test is the test of Playwright with one more automatic check: no request of
// the browser leaves the loopback address 127.0.0.1 (no CDN, font, telemetry
// or other host; Global Constraints of J3c).
export const test = base.extend<{ loopbackOnly: void }>({
  loopbackOnly: [
    async ({ context }, use) => {
      const outside: string[] = [];
      context.on("request", (r) => {
        const u = new URL(r.url());
        if (["http:", "https:", "ws:", "wss:"].includes(u.protocol) && u.hostname !== "127.0.0.1") {
          outside.push(r.url());
        }
      });
      await use();
      expect(outside, "requêtes du navigateur hors de 127.0.0.1").toEqual([]);
    },
    { auto: true },
  ],
});

// The personas of the fake issuer: platform administrator, administrator and
// viewer of equipe-a, and a user without any role.
export type Persona = "admin" | "chef-a" | "lecteur-a" | "sans-role";

// resetBackend puts jazo-api-dev back in its initial state: seed data,
// personas, no revocation, no failed backend or token endpoint, and the access
// token lifetime (tokenLifetime, a Go duration such as "20s", for this test
// only; 5 minutes otherwise).
export async function resetBackend(options: { tokenLifetime?: string } = {}): Promise<void> {
  const params: Record<string, string> = {};
  if (options.tokenLifetime) {
    params.tokenLifetime = options.tokenLifetime;
  }
  await devPost("/__dev/reset", params);
}

// revokePersona ends every session of persona at the fake issuer, as an
// administrator would in Keycloak: its next renewal fails.
export async function revokePersona(persona: Persona): Promise<void> {
  await devPost("/__dev/revoke", { persona });
}

// failBackend makes a dependency fail until resetBackend: loki or prometheus
// (the API answers 503 backend_unavailable), or token (the token endpoint of
// the issuer answers 503, as a stopped Keycloak would).
export async function failBackend(backend: "loki" | "prometheus" | "token"): Promise<void> {
  await devPost("/__dev/fail", { backend });
}

async function devPost(path: string, params: Record<string, string>): Promise<void> {
  const url = new URL(path, ISSUER_ORIGIN);
  for (const [k, v] of Object.entries(params)) {
    url.searchParams.set(k, v);
  }
  const ctx = await request.newContext({ ignoreHTTPSErrors: true });
  try {
    const res = await ctx.post(url.toString());
    expect(res.status(), `POST ${path}`).toBe(204);
  } finally {
    await ctx.dispose();
  }
}

// loginAs opens the console and signs in as persona. The console redirects to
// the fake issuer, which shows its sign-in page, or, when its session for this
// browser context is still live, sends the browser straight back: loginAs
// waits for whichever comes first, then for the console to be back on its own
// origin, out of /auth/callback/, with its session (« Se déconnecter », shown
// to every persona). A live issuer session of another persona in the same
// browser context signs that one in: between personas, use a new context or
// resetBackend().
export async function loginAs(page: Page, persona: Persona): Promise<void> {
  const isCallback = (u: URL) => u.origin === CONSOLE_ORIGIN && u.pathname.startsWith("/auth/callback/");
  const callback = page.waitForURL(isCallback, { waitUntil: "commit" }).then(() => "callback" as const);
  await page.goto("/");
  const button = page.getByRole("button", { name: persona, exact: true });
  const first = await Promise.race([callback, button.waitFor().then(() => "page" as const)]).catch(() => "none" as const);
  if (first === "page") {
    await button.click();
    await callback;
  } else if (first === "none") {
    throw new Error(`loginAs(${persona}) : ni la page de connexion de l'émetteur ni le retour à la console`);
  }
  // The loser of the race times out later: never an unhandled rejection.
  callback.catch(() => undefined);
  await page.waitForURL((u) => u.origin === CONSOLE_ORIGIN && !u.pathname.startsWith("/auth/callback/"));
  await expect(page.getByRole("button", { name: "Se déconnecter" })).toBeVisible();
}
