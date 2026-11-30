// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { BrowserContext, Page, Request } from "@playwright/test";

import { CONSOLE_ORIGIN, expect, failBackend, ISSUER_ORIGIN, loginAs, resetBackend, revokePersona, test, type Persona } from "./fixtures";

const AUTH = `${ISSUER_ORIGIN}/realms/jazo/protocol/openid-connect/auth`;
const TOKEN = `${ISSUER_ORIGIN}/realms/jazo/protocol/openid-connect/token`;
const JWT = /eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\./;

const menus: Partial<Record<Persona, string[]>> = {
  admin: ["Vue d'ensemble", "Locataires", "Modèles", "Clés API", "Journal d'audit", "Vues Grafana"],
  "chef-a": ["Vue d'ensemble", "Locataires", "Modèles", "Clés API", "Journal d'audit"],
  "lecteur-a": ["Vue d'ensemble", "Locataires", "Modèles", "Clés API"],
};

// authorizeRequests records the navigations to the authorization endpoint of
// the issuer from now on.
function authorizeRequests(page: Page): string[] {
  const seen: string[] = [];
  page.on("request", (r: Request) => {
    if (r.url().startsWith(AUTH)) {
      seen.push(r.url());
    }
  });
  return seen;
}

// overview: the overview has read the API (its first figure, for the
// platform administrator and for a team role alike).
const overview = (page: Page) => page.getByRole("main").getByText("Coût horaire").first();
// The alerts of the console (Next.js adds an empty route announcer with the
// same role outside of main).
const alert = (page: Page) => page.getByRole("main").getByRole("alert");

// issuedTokens records the access, refresh and ID tokens the token endpoint
// gives from now on (sign-in and renewals).
function issuedTokens(page: Page): string[] {
  const issued: string[] = [];
  page.on("response", async (r) => {
    if (r.url() === TOKEN && r.request().method() === "POST" && r.ok()) {
      const body = (await r.json()) as Record<string, unknown>;
      for (const k of ["access_token", "refresh_token", "id_token"]) {
        if (typeof body[k] === "string") {
          issued.push(body[k]);
        }
      }
    }
  });
  return issued;
}

// expectNoTokenStored: neither storage of the browser holds a JWT-shaped
// string or one of the issued tokens.
async function expectNoTokenStored(page: Page, context: BrowserContext, issued: string[]): Promise<void> {
  const local = (await context.storageState()).origins.flatMap((o) => o.localStorage.flatMap((e) => [e.name, e.value]));
  // Read as a page script would; a string, as the rules of the console code
  // forbid naming this storage.
  const session = (await page.evaluate("Object.entries(window.sessionStorage).flat()")) as string[];
  for (const v of [...local, ...session]) {
    expect(v).not.toMatch(JWT);
    for (const t of issued) {
      expect(v).not.toContain(t);
    }
  }
}

test.beforeEach(async () => {
  await resetBackend();
});

for (const [persona, labels] of Object.entries(menus) as [Persona, string[]][]) {
  test(`${persona} se connecte et voit ses menus, son nom et la version`, async ({ page }) => {
    await loginAs(page, persona);
    const nav = page.getByRole("navigation", { name: "Navigation principale" });
    await expect(nav.getByRole("link")).toHaveText(labels);
    await expect(page.getByRole("banner").getByText(persona, { exact: true })).toBeVisible();
    await expect(page.getByText("Plateforme JAZO, version dev")).toBeVisible();
    await expect(overview(page)).toBeVisible();
    expect(page.url()).toBe(`${CONSOLE_ORIGIN}/`);
  });
}

test("sans-role voit « Aucun droit sur cette console » et seul /api/v1/me est appelé", async ({ page }) => {
  const api: string[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.origin === CONSOLE_ORIGIN && u.pathname.startsWith("/api/")) {
      api.push(`${r.method()} ${u.pathname}`);
    }
  });
  await loginAs(page, "sans-role");
  await expect(page.getByRole("heading", { name: "Aucun droit sur cette console" })).toBeVisible();
  await expect(page.getByRole("navigation")).toHaveCount(0);
  await page.waitForLoadState("networkidle");
  expect(api).toEqual(["GET /api/v1/me"]);
});

test("rechargement : retour sur le même écran sans page de choix", async ({ page }) => {
  await loginAs(page, "admin");
  const back = () => page.waitForURL((u) => u.pathname.startsWith("/auth/callback/"), { waitUntil: "commit" });
  let callback = back();
  await page.goto("/?vue=essai");
  await callback;
  await page.waitForURL(`${CONSOLE_ORIGIN}/?vue=essai`);
  await expect(overview(page)).toBeVisible();

  const choicePages: string[] = [];
  page.on("response", (r) => {
    if (r.url().startsWith(AUTH) && r.status() === 200) {
      choicePages.push(r.url());
    }
  });
  const authorize = authorizeRequests(page);
  callback = back();
  await page.reload();
  await callback;
  await page.waitForURL(`${CONSOLE_ORIGIN}/?vue=essai`);
  await expect(page.getByRole("button", { name: "Se déconnecter" })).toBeVisible();
  await expect(overview(page)).toBeVisible();
  expect(authorize).toHaveLength(1);
  expect(choicePages).toEqual([]);
});

test("déconnexion : retour à la page de choix, et l'ancien jeton n'est plus présenté", async ({ page }) => {
  const bearers: string[] = [];
  page.on("request", (r) => {
    const a = r.headers()["authorization"];
    if (r.url().startsWith(`${CONSOLE_ORIGIN}/api/v1/`) && a) {
      bearers.push(a);
    }
  });
  await loginAs(page, "chef-a");
  await expect(overview(page)).toBeVisible();
  expect(bearers.length).toBeGreaterThan(0);
  const old = bearers.at(-1);

  const oldAfter: string[] = [];
  page.on("request", (r) => {
    if (r.headers()["authorization"] === old) {
      oldAfter.push(r.url());
    }
  });
  await page.getByRole("button", { name: "Se déconnecter" }).click();
  await expect(page.getByRole("button", { name: "chef-a", exact: true })).toBeVisible();
  expect(new URL(page.url()).origin).toBe(ISSUER_ORIGIN);
  await page.waitForLoadState("networkidle");
  expect(oldAfter).toEqual([]);
});

test("déconnexion depuis le journal d'audit, puis Précédent : aucune adresse du journal ne revient", async ({ page }) => {
  await resetBackend();
  await loginAs(page, "admin");
  await page.getByRole("navigation", { name: "Navigation principale" }).getByRole("link", { name: "Journal d'audit" }).click();
  const journal = page.getByRole("table", { name: "Journal d'audit" });
  await expect(journal).toContainText("alice@equipe-a.example");
  expect(new URL(page.url()).pathname).toBe("/audit/");

  // The listener of the restorations from the back/forward cache is in the
  // build: a pageshow marked persisted reloads the page.
  const reloaded = page.waitForEvent("load");
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
  await reloaded;
  await expect(journal).toContainText("alice@equipe-a.example");

  const auditReads: string[] = [];
  page.on("request", (r) => {
    if (r.url().startsWith(`${CONSOLE_ORIGIN}/api/v1/audit`)) {
      auditReads.push(r.url());
    }
  });
  // What the console shows from the sign-out on.
  const seen: string[] = [];
  page.on("framenavigated", (f) => {
    if (f === page.mainFrame()) {
      seen.push(f.url());
    }
  });
  await page.getByRole("button", { name: "Se déconnecter" }).click();
  await expect(page.getByRole("button", { name: "admin", exact: true })).toBeVisible();

  // Back to the address of the journal (the history holds, after it, the
  // return of the logout to / and the sign-in page of the issuer).
  const atJournal = page.waitForURL(`${CONSOLE_ORIGIN}/audit/`, { waitUntil: "commit" });
  await page.evaluate(() => history.go(-2));
  await atJournal;
  await expect(page.getByText("alice@equipe-a.example")).toHaveCount(0);
  // The console has no session any more: it goes back to the issuer, or,
  // less than 30 s after its last redirect (the return of the logout), shows
  // its error page (redirect guard).
  await expect(
    page.getByRole("button", { name: "admin", exact: true }).or(page.getByRole("heading", { name: "Connexion impossible" })),
  ).toBeVisible();
  await expect(page.getByText("alice@equipe-a.example")).toHaveCount(0);
  expect(auditReads).toEqual([]);
  expect(seen.some((u) => u === `${CONSOLE_ORIGIN}/audit/`)).toBe(true);
});

test("jeton de 20 secondes : l'écran reste utilisable après 45 secondes, sans jeton stocké", async ({ page, context }) => {
  test.setTimeout(90_000);
  await resetBackend({ tokenLifetime: "20s" });
  const issued = issuedTokens(page);
  await loginAs(page, "admin");
  await expect(overview(page)).toBeVisible();

  const authorize = authorizeRequests(page);
  const refreshes: number[] = [];
  page.on("response", (r) => {
    if (r.url() === TOKEN && r.request().method() === "POST" && (r.request().postData() ?? "").includes("grant_type=refresh_token")) {
      refreshes.push(r.status());
    }
  });
  await page.waitForTimeout(45_000);
  const answer = page.waitForResponse((r) => r.url() === `${CONSOLE_ORIGIN}/api/v1/metrics/overview`);
  await page.getByRole("button", { name: "Actualiser" }).click();
  expect((await answer).status()).toBe(200);
  await expect(overview(page)).toBeVisible();
  await expect(alert(page)).toHaveCount(0);
  expect(refreshes).toEqual([200]);
  expect(authorize).toEqual([]);
  expect(page.url()).toBe(`${CONSOLE_ORIGIN}/`);
  // The renewed tokens are not stored either.
  expect(issued.length).toBeGreaterThanOrEqual(5);
  await expectNoTokenStored(page, context, issued);
});

test("après une révocation, l'appel suivant ramène à la connexion, sans boucle", async ({ page }) => {
  await resetBackend({ tokenLifetime: "8s" });
  await loginAs(page, "chef-a");
  await expect(overview(page)).toBeVisible();
  await revokePersona("chef-a");
  // The access token expires; its renewal is refused.
  await page.waitForTimeout(9_000);

  const authorize = authorizeRequests(page);
  await page.getByRole("button", { name: "Actualiser" }).click();
  await expect(page.getByRole("button", { name: "chef-a", exact: true })).toBeVisible();
  await page.waitForTimeout(3_000);
  expect(authorize).toHaveLength(1);
  expect(page.url().startsWith(AUTH)).toBe(true);

  // Signing in again brings the person back to the console.
  await page.getByRole("button", { name: "chef-a", exact: true }).click();
  await expect(page.getByRole("button", { name: "Se déconnecter" })).toBeVisible();
  await expect(overview(page)).toBeVisible();
});

test("émetteur arrêté pendant l'usage : une page d'erreur avec « Réessayer », sans boucle", async ({ page }) => {
  await resetBackend({ tokenLifetime: "8s" });
  await loginAs(page, "admin");
  await expect(overview(page)).toBeVisible();
  await failBackend("token");
  await page.waitForTimeout(9_000);

  const authorize = authorizeRequests(page);
  await page.getByRole("button", { name: "Actualiser" }).click();
  await expect(page.getByRole("heading", { name: "Connexion impossible" })).toBeVisible();
  await expect(alert(page)).toHaveText("La connexion n'a pas pu être terminée.");
  await page.waitForTimeout(3_000);
  expect(authorize).toHaveLength(1);
  await expect(page.getByRole("button", { name: "Réessayer" })).toBeVisible();
});

test("aucun jeton dans le stockage du navigateur après la connexion", async ({ page, context }) => {
  const issued = issuedTokens(page);
  await loginAs(page, "admin");
  await expect(overview(page)).toBeVisible();
  expect(issued.length).toBeGreaterThanOrEqual(3);
  await expectNoTokenStored(page, context, issued);
});

test("refus sur la page de l'émetteur : page d'erreur et « Réessayer »", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Refuser" }).click();
  await expect(page.getByRole("heading", { name: "Connexion impossible" })).toBeVisible();
  await expect(alert(page)).toHaveText("La connexion a été refusée.");
  await page.getByRole("button", { name: "Réessayer" }).click();
  await expect(page.getByRole("button", { name: "admin", exact: true })).toBeVisible();
});

test("retour de l'émetteur avec un état inconnu : page d'erreur, pas de page blanche", async ({ page }) => {
  await page.goto("/auth/callback/?code=abc&state=inconnu");
  await expect(page.getByRole("heading", { name: "Connexion impossible" })).toBeVisible();
  await expect(alert(page)).toHaveText("Cette réponse de connexion est inconnue ou a expiré.");
  await expect(page.getByRole("button", { name: "Réessayer" })).toBeVisible();
});
