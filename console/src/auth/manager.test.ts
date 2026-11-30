// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { InMemoryWebStorage, OidcClient, UserManager, WebStorageStateStore, type User } from "oidc-client-ts";
import { afterEach, describe, expect, it, vi } from "vitest";

import { endpointsOf, type ConsoleConfig } from "./config";
import {
  LAST_REDIRECT_KEY,
  LAST_SESSION_LOSS_KEY,
  beginSignIn,
  createSession,
  createUserManager,
  managerSettings,
  sessionLossGuard,
  redirectGuard,
  safeReturnPath,
  type RedirectGuard,
} from "./manager";

const ORIGIN = "https://console.jazo.test:8443";
const cfg: ConsoleConfig = {
  issuer: "https://auth.jazo.test:8443/realms/jazo",
  clientId: "jazo-console",
  grafanaUrl: "https://grafana.jazo.test:8443/",
  version: "1.0.0",
};

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("managerSettings", () => {
  it("asks for a code with PKCE, openid profile email, keeps the user in memory and the state in the given storage", () => {
    const state = new InMemoryWebStorage();
    const s = managerSettings(cfg, ORIGIN, state);
    expect(s.response_type).toBe("code");
    expect(s.disablePKCE).toBe(false);
    expect(s.scope).toBe("openid profile email");
    expect(s.scope).not.toContain("offline_access");
    expect(s.loadUserInfo).toBe(false);
    expect(s.automaticSilentRenew).toBe(false);
    expect(s.monitorSession).toBe(false);
    expect(s.redirect_uri).toBe(`${ORIGIN}/auth/callback/`);
    expect(s.post_logout_redirect_uri).toBe(`${ORIGIN}/`);
    expect(s.userStore).toBeInstanceOf(WebStorageStateStore);
    // The user (and its tokens) in a memory of its own, never in the storage
    // that keeps the PKCE state.
    const userStorage = (s.userStore as unknown as { _store: unknown })._store;
    expect(userStorage).toBeInstanceOf(InMemoryWebStorage);
    expect(userStorage).not.toBe(state);
    expect((s.stateStore as unknown as { _store: unknown })._store).toBe(state);
  });

  it("gives the full metadata built from the issuer, so that nothing is discovered", () => {
    expect(managerSettings(cfg, ORIGIN, new InMemoryWebStorage()).metadata).toEqual({
      issuer: cfg.issuer,
      authorization_endpoint: `${cfg.issuer}/protocol/openid-connect/auth`,
      token_endpoint: `${cfg.issuer}/protocol/openid-connect/token`,
      end_session_endpoint: `${cfg.issuer}/protocol/openid-connect/logout`,
    });
    expect(endpointsOf(`${cfg.issuer}/`).token_endpoint).toBe(`${cfg.issuer}/protocol/openid-connect/token`);
  });

  it("builds the authorization request without any network call (no discovery, no keys)", async () => {
    const fetchSpy = vi.fn(() => Promise.reject(new Error("no network in this test")));
    vi.stubGlobal("fetch", fetchSpy);
    const client = new OidcClient(managerSettings(cfg, ORIGIN, new InMemoryWebStorage()));
    const req = await client.createSigninRequest({ url_state: "/locataires/" });
    const u = new URL(req.url);
    expect(u.origin + u.pathname).toBe(`${cfg.issuer}/protocol/openid-connect/auth`);
    expect(u.searchParams.get("response_type")).toBe("code");
    expect(u.searchParams.get("code_challenge_method")).toBe("S256");
    expect(u.searchParams.get("code_challenge")).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(u.searchParams.get("scope")).toBe("openid profile email");
    expect(u.searchParams.get("redirect_uri")).toBe(`${ORIGIN}/auth/callback/`);
    expect(u.searchParams.get("state")).toMatch(/;\/locataires\/$/);
    expect(fetchSpy).not.toHaveBeenCalled();
  });
});

describe("createUserManager", () => {
  // Keycloak compares the redirect and post-logout URIs as strings with the
  // values registered from JAZO_CONSOLE_ORIGIN (secrets.Vars): both sides use
  // the origin as the browser serialises it (no :443).
  it("builds redirect_uri and post_logout_redirect_uri from window.location.origin", () => {
    const m = createUserManager(cfg, undefined, new InMemoryWebStorage());
    expect(m.settings.redirect_uri).toBe(`${window.location.origin}/auth/callback/`);
    expect(m.settings.post_logout_redirect_uri).toBe(`${window.location.origin}/`);
  });
});

describe("safeReturnPath", () => {
  it.each([
    ["/", "/"],
    ["/locataires/", "/locataires/"],
    ["/locataires/detail/?nom=equipe-a#cles", "/locataires/detail/?nom=equipe-a#cles"],
  ])("keeps %s", (raw, want) => {
    expect(safeReturnPath(raw, ORIGIN)).toBe(want);
  });

  it.each([
    "//evil.example/x",
    "/\\evil.example",
    "\\\\evil.example",
    "https://evil.example/",
    `${ORIGIN}/locataires/`,
    "javascript:alert(1)",
    "locataires/",
    "",
    "/\tevil",
    "/auth/callback/?code=x",
    "/" + "a".repeat(3000),
    undefined,
    42,
  ])("refuses %s", (raw) => {
    expect(safeReturnPath(raw, ORIGIN)).toBe("/");
  });
});

describe("redirectGuard", () => {
  it("refuses a second redirect within 30 seconds", () => {
    const storage = new InMemoryWebStorage();
    let now = 1_000_000;
    const g = redirectGuard(storage, () => now);
    expect(g.tryRedirect()).toBe(true);
    expect(storage.getItem(LAST_REDIRECT_KEY)).toBe("1000000");
    now += 29_000;
    expect(g.tryRedirect()).toBe(false);
    now += 2_000;
    expect(g.tryRedirect()).toBe(true);
  });

  it("allows a new redirect once the session is confirmed", () => {
    const storage = new InMemoryWebStorage();
    const g = redirectGuard(storage, () => 5_000_000);
    expect(g.tryRedirect()).toBe(true);
    g.confirm();
    expect(storage.getItem(LAST_REDIRECT_KEY) ?? null).toBeNull();
    expect(g.tryRedirect()).toBe(true);
  });

  it("keeps only a timestamp", () => {
    const storage = new InMemoryWebStorage();
    redirectGuard(storage, () => 7).tryRedirect();
    expect(storage.length).toBe(1);
    expect(storage.getItem(LAST_REDIRECT_KEY)).toMatch(/^\d+$/);
  });
});

describe("sessionLossGuard", () => {
  it("refuses a second session loss within 30 seconds, and keeps its own key", () => {
    const storage = new InMemoryWebStorage();
    let now = 1_000_000;
    const g = sessionLossGuard(storage, () => now);
    expect(g.tryRedirect()).toBe(true);
    expect(storage.getItem(LAST_SESSION_LOSS_KEY)).toBe("1000000");
    expect(storage.getItem(LAST_REDIRECT_KEY) ?? null).toBeNull();
    // A sign-in confirmed in between does not clear it (only « Réessayer »).
    redirectGuard(storage, () => now).confirm();
    now += 20_000;
    expect(g.tryRedirect()).toBe(false);
    now += 11_000;
    expect(g.tryRedirect()).toBe(true);
  });
});

describe("beginSignIn", () => {
  it("redirects once, then reports a loop without redirecting again", async () => {
    let allowed = true;
    const guard: RedirectGuard = { tryRedirect: () => ((allowed = !allowed), !allowed), confirm: () => undefined };
    const signinRedirect = vi.fn(() => Promise.resolve());
    const manager = { signinRedirect } as unknown as UserManager;
    expect(await beginSignIn(manager, guard, "/cles/")).toBe("redirecting");
    expect(signinRedirect).toHaveBeenCalledWith({ url_state: "/cles/" });
    expect(await beginSignIn(manager, guard, "/cles/")).toBe("loop");
    expect(signinRedirect).toHaveBeenCalledTimes(1);
  });
});

function fakeManager(user: Partial<User> | null, renewed: Partial<User> | Error) {
  let current = user;
  const signinSilent = vi.fn(async () => {
    if (renewed instanceof Error) {
      throw renewed;
    }
    current = renewed;
    return renewed as User;
  });
  const removeUser = vi.fn(async () => {
    current = null;
  });
  return { manager: { getUser: async () => current as User | null, signinSilent, removeUser } as unknown as UserManager, signinSilent, removeUser };
}

describe("createSession", () => {
  it("gives the access token while it is not about to expire", async () => {
    const { manager, signinSilent } = fakeManager({ access_token: "a1", refresh_token: "r", expires_in: 200 }, { access_token: "a2" });
    expect(await createSession(manager).token()).toBe("a1");
    expect(signinSilent).not.toHaveBeenCalled();
  });

  it("renews by refresh token first when the token is about to expire", async () => {
    const { manager, signinSilent } = fakeManager({ access_token: "a1", refresh_token: "r", expires_in: 3 }, { access_token: "a2", expires_in: 300 });
    expect(await createSession(manager).token()).toBe("a2");
    expect(signinSilent).toHaveBeenCalledTimes(1);
  });

  it("never renews without a refresh token (no iframe renewal)", async () => {
    const { manager, signinSilent } = fakeManager({ access_token: "a1", expires_in: 0 }, { access_token: "a2" });
    expect(await createSession(manager).renew()).toBeNull();
    expect(signinSilent).not.toHaveBeenCalled();
  });

  it("shares one renewal between concurrent callers", async () => {
    const { manager, signinSilent } = fakeManager({ access_token: "a1", refresh_token: "r", expires_in: 300 }, { access_token: "a2" });
    const s = createSession(manager);
    expect(await Promise.all([s.renew(), s.renew(), s.renew()])).toEqual(["a2", "a2", "a2"]);
    expect(signinSilent).toHaveBeenCalledTimes(1);
  });

  it("forgets the user when the renewal is refused", async () => {
    const { manager, removeUser } = fakeManager({ access_token: "a1", refresh_token: "r", expires_in: 300 }, new Error("invalid_grant"));
    const s = createSession(manager);
    expect(await s.renew()).toBeNull();
    expect(removeUser).toHaveBeenCalledTimes(1);
    expect(await s.token()).toBeNull();
  });
});
