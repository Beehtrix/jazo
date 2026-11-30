// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { createHash, randomBytes } from "node:crypto";
import http from "node:http";

import { CONSOLE_ORIGIN, expect, failBackend, ISSUER_ORIGIN, loginAs, resetBackend, revokePersona, test } from "./fixtures";

const CALLBACK = `${CONSOLE_ORIGIN}/auth/callback/`;
const ENDPOINTS = `${ISSUER_ORIGIN}/realms/jazo/protocol/openid-connect`;

declare global {
  interface Window {
    __cspViolations: string[];
  }
}

test.beforeEach(async () => {
  await resetBackend();
});

test("la vue d'ensemble se charge sous sa CSP, connexion comprise, sans violation", async ({ page }) => {
  // Injected by the browser driver, outside the page's policy.
  await page.addInitScript(() => {
    window.__cspViolations = [];
    document.addEventListener("securitypolicyviolation", (e) => {
      window.__cspViolations.push(`${e.violatedDirective} ${e.blockedURI}`);
    });
  });
  const messages: string[] = [];
  page.on("console", (m) => messages.push(m.text()));
  page.on("pageerror", (e) => messages.push(e.message));

  const res = await page.request.get("/");
  expect(res.status()).toBe(200);
  const csp = res.headers()["content-security-policy"] ?? "";
  expect(csp).toContain("default-src 'none'");
  expect(csp).toMatch(/script-src 'self'( 'sha256-[A-Za-z0-9+/=]+')+;/);
  expect(csp).toContain(`connect-src 'self' ${ISSUER_ORIGIN}`);
  expect(csp).not.toContain("unsafe-inline");
  expect(csp).not.toContain("unsafe-eval");

  await loginAs(page, "admin");
  await expect(page.getByRole("heading", { level: 1, name: "Vue d'ensemble" })).toBeVisible();
  await expect(page.getByRole("main").getByText("Coût horaire").first()).toBeVisible();
  await expect(page.locator("html")).toHaveAttribute("lang", "fr");
  await page.waitForLoadState("networkidle");

  expect(await page.evaluate(() => window.__cspViolations)).toEqual([]);
  expect(messages.filter((m) => /content security policy|content-security-policy|refused to/i.test(m))).toEqual([]);
});

test("l'émetteur factice connecte une personne et renvoie à la console avec code et état", async ({ page, request }) => {
  await resetBackend({ tokenLifetime: "20s" });
  const verifier = randomBytes(32).toString("base64url");
  const challenge = createHash("sha256").update(verifier).digest("base64url");
  const auth = new URL(`${ENDPOINTS}/auth`);
  auth.search = new URLSearchParams({
    response_type: "code",
    client_id: "jazo-console",
    redirect_uri: CALLBACK,
    scope: "openid",
    state: "etat-smoke",
    code_challenge: challenge,
    code_challenge_method: "S256",
  }).toString();

  await page.goto(auth.toString());
  for (const persona of ["admin", "chef-a", "lecteur-a", "sans-role"]) {
    await expect(page.getByRole("button", { name: persona, exact: true })).toBeVisible();
  }
  await page.getByRole("button", { name: "lecteur-a", exact: true }).click();
  await page.waitForURL((u) => u.href.startsWith(CALLBACK));
  const back = new URL(page.url());
  expect(back.searchParams.get("state")).toBe("etat-smoke");
  const code = back.searchParams.get("code") ?? "";
  expect(code).not.toBe("");

  const tokenRes = await request.post(`${ENDPOINTS}/token`, {
    form: { grant_type: "authorization_code", client_id: "jazo-console", code, redirect_uri: CALLBACK, code_verifier: verifier },
  });
  expect(tokenRes.status()).toBe(200);
  const token = (await tokenRes.json()) as { access_token: string; expires_in: number; refresh_token: string };
  expect(token.expires_in).toBe(20);

  const me = await request.get("/api/v1/me", { headers: { Authorization: `Bearer ${token.access_token}` } });
  expect(me.status()).toBe(200);
  expect(await me.json()).toMatchObject({ username: "lecteur-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "viewer" }] });

  // The test routes of Task 3: a stopped token endpoint, then a revocation.
  const renew = () =>
    request.post(`${ENDPOINTS}/token`, {
      form: { grant_type: "refresh_token", client_id: "jazo-console", refresh_token: token.refresh_token },
    });
  expect((await renew()).status()).toBe(200);
  await failBackend("token");
  expect((await renew()).status()).toBe(503);
});

test("revokePersona fait échouer le renouvellement suivant", async ({ page, request }) => {
  const verifier = randomBytes(32).toString("base64url");
  const auth = new URL(`${ENDPOINTS}/auth`);
  auth.search = new URLSearchParams({
    response_type: "code",
    client_id: "jazo-console",
    redirect_uri: CALLBACK,
    scope: "openid",
    state: "etat-revocation",
    code_challenge: createHash("sha256").update(verifier).digest("base64url"),
    code_challenge_method: "S256",
  }).toString();
  await page.goto(auth.toString());
  await page.getByRole("button", { name: "chef-a", exact: true }).click();
  await page.waitForURL((u) => u.href.startsWith(CALLBACK));
  const code = new URL(page.url()).searchParams.get("code") ?? "";
  const tokenRes = await request.post(`${ENDPOINTS}/token`, {
    form: { grant_type: "authorization_code", client_id: "jazo-console", code, redirect_uri: CALLBACK, code_verifier: verifier },
  });
  const { refresh_token } = (await tokenRes.json()) as { refresh_token: string };
  await revokePersona("chef-a");
  const renewed = await request.post(`${ENDPOINTS}/token`, {
    form: { grant_type: "refresh_token", client_id: "jazo-console", refresh_token },
  });
  expect(renewed.status()).toBe(400);
  expect(await renewed.json()).toMatchObject({ error: "invalid_grant" });
});

// A raw client may send dot segments that a browser would remove: the
// redirect of the mux must end on the HTML 404 page of the console, under its
// CSP, not outside the API's guard.
test("/api/v1/../x, redirigé vers /api/x, finit sur la page 404 de la console, avec sa CSP", async ({ request }) => {
  const redirect = await new Promise<{ status?: number; location?: string }>((resolve, reject) => {
    const origin = new URL(CONSOLE_ORIGIN);
    const req = http.get({ host: origin.hostname, port: Number(origin.port), path: "/api/v1/../x" }, (res) => {
      res.resume();
      resolve({ status: res.statusCode, location: res.headers.location });
    });
    req.on("error", reject);
  });
  expect([301, 307, 308]).toContain(redirect.status);
  const location = redirect.location ?? "";
  expect(location).toBe("/api/x");
  const res = await request.get(location);
  expect(res.status()).toBe(404);
  expect(res.headers()["content-type"]).toContain("text/html");
  expect(res.headers()["content-security-policy"]).toContain("default-src 'none'");
  expect(await res.text()).toContain("Page introuvable");
});
