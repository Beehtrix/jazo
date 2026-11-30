// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { InMemoryWebStorage, UserManager, type User } from "oidc-client-ts";
import { afterEach, describe, expect, it, vi } from "vitest";

import { completeSignIn } from "./callback";
import { createUserManager } from "./manager";

const ORIGIN = "https://console.jazo.test:8443";
const cfg = { issuer: "https://auth.jazo.test:8443/realms/jazo", clientId: "jazo-console", grafanaUrl: "https://grafana.jazo.test:8443/", version: "1" };
const CALLBACK = `${ORIGIN}/auth/callback/`;

afterEach(() => {
  vi.unstubAllGlobals();
});

function realManager(): UserManager {
  return createUserManager(cfg, ORIGIN, new InMemoryWebStorage());
}

describe("completeSignIn", () => {
  it("shows an error for error=access_denied", async () => {
    const r = await completeSignIn(realManager(), `${CALLBACK}?error=access_denied&state=abc`, ORIGIN);
    expect(r).toEqual({ kind: "error", message: "La connexion a été refusée." });
  });

  it("does not echo an error code that does not look like one", async () => {
    const r = await completeSignIn(realManager(), `${CALLBACK}?error=${encodeURIComponent("<script>alert(1)</script>")}`, ORIGIN);
    expect(r).toEqual({ kind: "error", message: "La connexion n'a pas abouti." });
  });

  it("shows an error for an unknown state, without calling the token endpoint", async () => {
    const fetchSpy = vi.fn(() => Promise.reject(new Error("no network")));
    vi.stubGlobal("fetch", fetchSpy);
    const r = await completeSignIn(realManager(), `${CALLBACK}?code=c&state=unknown`, ORIGIN);
    expect(r).toEqual({ kind: "error", message: "Cette réponse de connexion est inconnue ou a expiré." });
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it("shows an error when the code or the state is missing", async () => {
    expect((await completeSignIn(realManager(), CALLBACK, ORIGIN)).kind).toBe("error");
    expect((await completeSignIn(realManager(), `${CALLBACK}?state=s`, ORIGIN)).kind).toBe("error");
  });

  it("shows a distinct error when the exchange itself fails", async () => {
    const manager = { signinRedirectCallback: () => Promise.reject(new Error("Network Error")) } as unknown as UserManager;
    expect(await completeSignIn(manager, `${CALLBACK}?code=c&state=s`, ORIGIN)).toEqual({ kind: "error", message: "La connexion n'a pas pu être terminée." });
  });

  it.each([
    ["success", async () => ({ url_state: "/" }) as unknown as User],
    ["failure", () => Promise.reject(new Error("No matching state found in storage"))],
  ])("removes code, state and error from the address bar after a %s", async (_name, callback) => {
    window.history.replaceState(null, "", "/auth/callback/?code=c&state=s&session_state=x&iss=i&error=e&error_description=d&error_uri=u&keep=1#h");
    const manager = { signinRedirectCallback: callback } as unknown as UserManager;
    await completeSignIn(manager, `${CALLBACK}?code=c&state=s`, ORIGIN);
    expect(window.location.pathname).toBe("/auth/callback/");
    expect(window.location.search).toBe("?keep=1");
    expect(window.location.hash).toBe("#h");
  });

  it.each([
    ["/locataires/detail/?nom=equipe-a", "/locataires/detail/?nom=equipe-a"],
    ["//evil.example/", "/"],
    ["https://evil.example/", "/"],
    [undefined, "/"],
  ])("returns to the url_state %s as %s", async (urlState, want) => {
    const manager = { signinRedirectCallback: async () => ({ url_state: urlState }) as unknown as User } as unknown as UserManager;
    expect(await completeSignIn(manager, `${CALLBACK}?code=c&state=s`, ORIGIN)).toEqual({ kind: "ok", returnPath: want });
  });
});
