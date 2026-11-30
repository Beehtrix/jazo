// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { apiFetch } from "@/api/client";
import { useApi } from "@/api/hooks";
import { Shell } from "@/components/Shell";

import { AuthProvider, useAuth } from "./AuthProvider";
import { browserSessionStorage, LAST_SESSION_LOSS_KEY, reloadOnRestore } from "./manager";

// The issuer and the API, faked: the manager of oidc-client-ts (one signed-in
// user or none, a refresh that always succeeds) and fetch (config, /me, and
// /api/v1/version answering 401 forever, as an API refusing the tokens).
const cfg = { issuer: "https://auth.jazo.test/realms/jazo", clientId: "jazo-console", grafanaUrl: "https://grafana.jazo.test/", version: "1" };
const signedIn = { access_token: "a", refresh_token: "r", expires_in: 300 };
let user: typeof signedIn | null = null;
// renewOK: the refresh token is accepted by the issuer.
let renewOK = true;
// removeFails: the store of the library refuses to forget the user.
let removeFails = false;
const signinRedirect = vi.fn(async () => undefined);
const signoutRedirect = vi.fn(async () => undefined);

vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn() }), usePathname: () => "/audit/" }));
vi.mock("./manager", async (importActual) => {
  const actual = await importActual<typeof import("./manager")>();
  return {
    ...actual,
    createUserManager: () => ({
      getUser: async () => user,
      removeUser: async () => {
        if (removeFails) {
          throw new Error("magasin indisponible");
        }
        user = null;
      },
      signinSilent: async () => {
        if (!renewOK) {
          throw new Error("refresh refusé");
        }
        return (user = { ...signedIn });
      },
      signinRedirect,
      signoutRedirect,
    }),
  };
});

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
  const path = String(input);
  if (path === "/console-config.json") {
    return json(200, cfg);
  }
  if (path === "/api/v1/me") {
    return json(200, { subject: "s", username: "chef-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "tenant-admin" }] });
  }
  if (path === "/api/v1/tenants/equipe-a") {
    return json(200, { name: "equipe-a", displayName: "adresse-privee@exemple.fr" });
  }
  return json(401, { error: { code: "unauthenticated", message: "jeton refusé" } });
});

// statuses records every status the console rendered: an error page that
// flashes before a redirect is seen here.
let statuses: string[] = [];

function Probe() {
  const auth = useAuth();
  statuses.push(auth.status);
  return (
    <>
      <p data-testid="status">{auth.status}</p>
      <p data-testid="message">{auth.message ?? ""}</p>
    </>
  );
}

// mounted tells whether Screen, and the answer its useApi keeps, is mounted.
let mounted = false;

// Screen is a screen of the console holding an answer of the API in its
// state (useApi) and showing it.
function Screen() {
  const { data } = useApi<{ displayName: string }>("/api/v1/tenants/equipe-a");
  useEffect(() => {
    mounted = true;
    return () => {
      mounted = false;
    };
  }, []);
  return <p>{data?.displayName ?? "…"}</p>;
}

// loadShell mounts the console with its frame around Screen and waits for
// the answer on screen.
async function loadShell() {
  user = { ...signedIn };
  render(
    <AuthProvider>
      <Shell>
        <Screen />
      </Shell>
    </AuthProvider>,
  );
  await waitFor(() => expect(screen.getByText("adresse-privee@exemple.fr")).toBeTruthy());
}

// left records, at the moment the console hands the browser to the issuer,
// whether anything of the person was still in the document or in memory.
function recordAtLeave(fn: typeof signinRedirect) {
  const left = { text: "", mounted: true };
  fn.mockImplementation(async () => {
    left.text = document.body.textContent ?? "";
    left.mounted = mounted;
    return undefined;
  });
  return left;
}

// load mounts the console as a page load would (the memory of the previous
// one is gone, the session storage stays) and waits for its state.
async function load(want: "authenticated" | "loading") {
  const view = render(
    <AuthProvider>
      <Probe />
    </AuthProvider>,
  );
  await waitFor(() => expect(screen.getByTestId("status").textContent).toBe(want));
  if (want === "loading") {
    await waitFor(() => expect(signinRedirect).toHaveBeenCalled());
  }
  return view;
}

beforeEach(() => {
  browserSessionStorage().clear();
  vi.stubGlobal("fetch", fetchMock);
  signinRedirect.mockClear();
  signoutRedirect.mockReset();
  signoutRedirect.mockImplementation(async () => undefined);
  mounted = false;
  user = null;
  renewOK = true;
  removeFails = false;
  statuses = [];
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("AuthProvider", () => {
  it("re-logs in once when a GET keeps answering 401 after /me, then shows the error page", async () => {
    user = { ...signedIn };
    const first = await load("authenticated");
    await act(async () => {
      await apiFetch("/api/v1/version").catch(() => undefined);
    });
    await waitFor(() => expect(signinRedirect).toHaveBeenCalledTimes(1));
    first.unmount();

    // Back from the issuer: /me answers, the next GET is refused again.
    user = { ...signedIn };
    await load("authenticated");
    await act(async () => {
      await apiFetch("/api/v1/version").catch(() => undefined);
    });
    await waitFor(() => expect(screen.getByTestId("status").textContent).toBe("error"));
    expect(screen.getByTestId("message").textContent).toContain("plusieurs fois de suite");
    expect(signinRedirect).toHaveBeenCalledTimes(1);
  });

  it("still signs in again on a reload after a normal sign-in", async () => {
    const first = await load("loading");
    expect(signinRedirect).toHaveBeenCalledTimes(1);
    first.unmount();
    user = { ...signedIn };
    const back = await load("authenticated");
    back.unmount();
    user = null; // reload: the memory is gone
    await load("loading");
    expect(signinRedirect).toHaveBeenCalledTimes(2);
  });

  it("counts one session loss when parallel requests see it, and redirects once without an error page", async () => {
    user = { ...signedIn };
    await load("authenticated");
    renewOK = false;
    await act(async () => {
      await Promise.all([
        apiFetch("/api/v1/version").catch(() => undefined),
        apiFetch("/api/v1/tenants").catch(() => undefined),
        apiFetch("/api/v1/metrics/overview").catch(() => undefined),
      ]);
    });
    await waitFor(() => expect(signinRedirect).toHaveBeenCalledTimes(1));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(signinRedirect).toHaveBeenCalledTimes(1);
    expect(statuses).not.toContain("error");
    // One loss recorded: a second, genuine one within 30 s is the loop.
    expect(browserSessionStorage().getItem(LAST_SESSION_LOSS_KEY)).not.toBeNull();
  });

  it("still shows the error page for a second genuine loss within 30 s after parallel requests", async () => {
    user = { ...signedIn };
    const first = await load("authenticated");
    renewOK = false;
    await act(async () => {
      await Promise.all([apiFetch("/api/v1/version").catch(() => undefined), apiFetch("/api/v1/tenants").catch(() => undefined)]);
    });
    await waitFor(() => expect(signinRedirect).toHaveBeenCalledTimes(1));
    first.unmount();

    // Back from the issuer, the session falls again at once.
    user = { ...signedIn };
    await load("authenticated");
    await act(async () => {
      await Promise.all([apiFetch("/api/v1/version").catch(() => undefined), apiFetch("/api/v1/tenants").catch(() => undefined)]);
    });
    await waitFor(() => expect(screen.getByTestId("status").textContent).toBe("error"));
    expect(screen.getByTestId("message").textContent).toContain("plusieurs fois de suite");
    expect(signinRedirect).toHaveBeenCalledTimes(1);
  });

  it("still redirects once when the user cannot be removed, with no unhandled rejection", async () => {
    user = { ...signedIn };
    await load("authenticated");
    renewOK = false;
    removeFails = true;
    await act(async () => {
      await Promise.all([apiFetch("/api/v1/version").catch(() => undefined), apiFetch("/api/v1/tenants").catch(() => undefined)]);
    });
    await waitFor(() => expect(signinRedirect).toHaveBeenCalledTimes(1));
    expect(statuses).not.toContain("error");
  });

  it("empties the screen and drops the screens' data before the sign-out redirect", async () => {
    const left = recordAtLeave(signoutRedirect);
    await loadShell();
    await userEvent.click(screen.getByRole("button", { name: "Se déconnecter" }));
    await waitFor(() => expect(signoutRedirect).toHaveBeenCalledTimes(1));
    expect(left.text).not.toContain("adresse-privee@exemple.fr");
    expect(left.text).not.toContain("chef-a");
    expect(left.mounted).toBe(false);
    expect(screen.queryByText("adresse-privee@exemple.fr")).toBeNull();
    expect(screen.getByRole("status").textContent).toContain("Redirection vers le service de connexion");
  });

  it("empties the screen and drops the screens' data before the redirect of a session loss", async () => {
    const left = recordAtLeave(signinRedirect);
    await loadShell();
    renewOK = false;
    await act(async () => {
      await apiFetch("/api/v1/version").catch(() => undefined);
    });
    await waitFor(() => expect(signinRedirect).toHaveBeenCalledTimes(1));
    expect(left.text).not.toContain("adresse-privee@exemple.fr");
    expect(left.text).not.toContain("chef-a");
    expect(left.mounted).toBe(false);
  });

  it("shows the error page, without the person's data, when the sign-out redirect fails", async () => {
    signoutRedirect.mockImplementation(async () => {
      throw new Error("injoignable");
    });
    await loadShell();
    await userEvent.click(screen.getByRole("button", { name: "Se déconnecter" }));
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("la déconnexion n'a pas abouti"));
    expect(screen.queryByText("adresse-privee@exemple.fr")).toBeNull();
  });
});

describe("reloadOnRestore", () => {
  function pageshow(persisted: boolean): Event {
    const e = new Event("pageshow");
    Object.defineProperty(e, "persisted", { value: persisted });
    return e;
  }

  it("reloads a page restored from the back/forward cache, and only that one", () => {
    const target = new EventTarget();
    const reload = vi.fn();
    const stop = reloadOnRestore(target as unknown as Window, reload);
    target.dispatchEvent(pageshow(false));
    expect(reload).not.toHaveBeenCalled();
    target.dispatchEvent(pageshow(true));
    expect(reload).toHaveBeenCalledTimes(1);
    stop();
    target.dispatchEvent(pageshow(true));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("is installed by AuthProvider on the window", async () => {
    const add = vi.spyOn(window, "addEventListener");
    await load("loading");
    expect(add.mock.calls.some(([type]) => type === "pageshow")).toBe(true);
    add.mockRestore();
  });
});
