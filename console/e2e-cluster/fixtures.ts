// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { test as base, expect, request, type BrowserContext, type Page } from "@playwright/test";

export { expect };

// The demonstration journey of the console against the cluster of make e2e
// (D41), run by the step c10_console_browser of test/e2e with, in its
// environment only: CONSOLE_URL, E2E_ADMIN_USER, E2E_ADMIN_PASSWORD,
// E2E_TENANT_ADMIN_USER, E2E_TENANT_ADMIN_PASSWORD. No password and no key
// value is ever written: not in a message, a title, a trace or a file.
//
// PLAYWRIGHT_NO_COPY_PROMPT (playwright.cluster.config.ts) only stops the
// snapshot of the page taken when a failed test closes its context. A failed
// assertion on a locator takes its own ARIA snapshot of the page and writes
// it into error-context.md all the same: while a page holds a secret (the
// sign-in page of Keycloak with the typed password, the dialog with the
// value of a key), the journey uses actions and waitFor only, and replaces
// their errors by a neutral one. The step c10_console_browser removes the
// results folder before and after the run.

// env reads a variable given by the step c10_console_browser.
function env(name: string): string {
  const v = process.env[name];
  if (!v) {
    throw new Error(`variable d'environnement ${name} absente : ce parcours se lance par make e2e (étape c10_console_browser)`);
  }
  return v;
}

export type Who = "admin" | "tenantAdmin";

function credentials(who: Who): { user: string; password: string } {
  return who === "admin"
    ? { user: env("E2E_ADMIN_USER"), password: env("E2E_ADMIN_PASSWORD") }
    : { user: env("E2E_TENANT_ADMIN_USER"), password: env("E2E_TENANT_ADMIN_PASSWORD") };
}

// Origins are those of the cluster the browser may contact: the console,
// Keycloak (auth.<domain>) and Grafana (grafana.<domain>), derived from
// CONSOLE_URL like the API gateway (api.<domain>, reached by the test only,
// never by the page), all on the port of the console. The issuer and the
// grafanaUrl of /console-config.json must name the same origins: the guard
// does not take its allowed hosts from the system under test.
export type Origins = { console: string; auth: string; grafana: string; gateway: string };

export function consoleOrigin(): string {
  return new URL(env("CONSOLE_URL")).origin;
}

// sibling is the origin of host <name>.<domain> for the console origin
// https://console.<domain>[:port].
export function sibling(console: string, name: string): string {
  const u = new URL(console);
  if (!u.hostname.startsWith("console.")) {
    throw new Error(`CONSOLE_URL ${console} : hôte sans « console. »`);
  }
  u.hostname = `${name}.${u.hostname.slice("console.".length)}`;
  return u.origin;
}

async function readOrigins(): Promise<Origins> {
  const console = consoleOrigin();
  const want: Origins = { console, auth: sibling(console, "auth"), grafana: sibling(console, "grafana"), gateway: sibling(console, "api") };
  const ctx = await request.newContext({ ignoreHTTPSErrors: true });
  try {
    const res = await ctx.get(`${console}/console-config.json`);
    expect(res.status(), "GET /console-config.json").toBe(200);
    const cfg = (await res.json()) as { issuer?: string; grafanaUrl?: string };
    if (!cfg.issuer || !cfg.grafanaUrl) {
      throw new Error("/console-config.json sans issuer ni grafanaUrl");
    }
    expect(new URL(cfg.issuer).origin, "origine de l'émetteur de /console-config.json").toBe(want.auth);
    expect(new URL(cfg.grafanaUrl).origin, "origine de grafanaUrl de /console-config.json").toBe(want.grafana);
    return want;
  } finally {
    await ctx.dispose();
  }
}

// cspMessage tells a report of a refusal by a Content-Security-Policy (or a
// frame-ancestors) in the console of Chromium.
export function cspMessage(text: string): boolean {
  return /Content[ -]Security[ -]Policy|frame-ancestors|Refused to (frame|load|connect|execute|apply|evaluate|display)/i.test(text);
}

// watch records what the guard of test refuses in context: a request of the
// browser (any page or frame) to another origin than the three of the
// cluster, and a refusal by a Content-Security-Policy.
function watch(context: BrowserContext, allowed: string[]) {
  const outside: string[] = [];
  const csp: string[] = [];
  context.on("request", (r) => {
    const u = new URL(r.url());
    if (["http:", "https:", "ws:", "wss:"].includes(u.protocol)) {
      const origin = `${u.protocol.replace("ws", "http")}//${u.host}`;
      if (!allowed.includes(origin)) {
        // The origin only: a path could carry a code or a state.
        outside.push(u.origin);
      }
    }
  });
  context.on("console", (m) => {
    if (cspMessage(m.text())) {
      csp.push(m.text().slice(0, 300));
    }
  });
  context.on("weberror", (e) => {
    if (cspMessage(e.error().message)) {
      csp.push(e.error().message.slice(0, 300));
    }
  });
  return { outside, csp };
}

// test is the test of Playwright with the origins of the cluster (read once
// per worker) and an automatic guard: no request of the browser leaves the
// console, Keycloak and Grafana, and no Content-Security-Policy refuses
// anything, on every page and frame of the test.
export const test = base.extend<{ guard: void }, { origins: Origins }>({
  origins: [
    async ({ playwright }, use) => {
      void playwright;
      await use(await readOrigins());
    },
    { scope: "worker" },
  ],
  guard: [
    async ({ context, origins }, use) => {
      const seen = watch(context, [origins.console, origins.auth, origins.grafana]);
      await use();
      expect([...new Set(seen.outside)], "requêtes du navigateur hors de la console, de Keycloak et de Grafana").toEqual([]);
      expect(seen.csp, "refus de la Content-Security-Policy").toEqual([]);
    },
    { auto: true },
  ],
});

// signIn opens the console, which sends the browser to the sign-in page of
// Keycloak (theme of Keycloak 26.8.2, fields #username and #password), signs
// who in, and waits for the console on its own origin, out of
// /auth/callback/, with « Se déconnecter ». Enter submits the form: no
// dependence on the label or id of its button. From the typed password to
// the return to the console, actions only, their error neutral (see the top
// of this file).
export async function signIn(page: Page, origins: Origins, who: Who): Promise<void> {
  const { user, password } = credentials(who);
  await page.goto(`${origins.console}/`);
  await page.waitForURL((u) => u.origin === origins.auth, { timeout: 60_000 });
  await page.locator("#username").fill(user);
  // keyboard.insertText and not fill: the call log of a failed fill prints
  // the value it was given.
  try {
    await page.locator("#password").focus();
    await page.keyboard.insertText(password);
    await page.locator("#password").press("Enter");
    await page.waitForURL((u) => u.origin === origins.console && !u.pathname.startsWith("/auth/callback/"), { timeout: 60_000 });
  } catch {
    throw new Error(`connexion de ${who} : pas de retour à la console après le formulaire de Keycloak (détail omis : la page porte le mot de passe saisi)`);
  }
  await expect(page.getByRole("button", { name: "Se déconnecter" })).toBeVisible({ timeout: 30_000 });
}

// completion asks the gateway for a short completion of model with key,
// from the test (outside the page), and returns the status and the reply. Nothing of the key leaves: a failed request is reported without the
// call log of Playwright, which lists the request headers.
export async function completion(origins: Origins, key: string, model: string): Promise<{ status: number; reply: string }> {
  const ctx = await request.newContext({ ignoreHTTPSErrors: true });
  try {
    const res = await ctx.post(`${origins.gateway}/v1/chat/completions`, {
      headers: { Authorization: `Bearer ${key}` },
      data: { model, messages: [{ role: "user", content: "Réponds en un mot : bonjour." }], max_tokens: 16 },
      timeout: 120_000,
    });
    if (res.status() !== 200) {
      return { status: res.status(), reply: "" };
    }
    const body = (await res.json()) as { choices?: { message?: { content?: string } }[] };
    return { status: 200, reply: body.choices?.[0]?.message?.content ?? "" };
  } catch {
    return { status: 0, reply: "" };
  } finally {
    await ctx.dispose();
  }
}
