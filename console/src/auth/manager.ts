// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Sign-in with oidc-client-ts (D36): authorization code with PKCE against the
// public client of the console, tokens kept in memory only, renewal by
// refresh token only. The library is given the full metadata of the issuer
// (no discovery document, no user info, no key fetch: it never validates a
// signature, jazo-api does).
import { InMemoryWebStorage, UserManager, WebStorageStateStore, type User, type UserManagerSettings } from "oidc-client-ts";

import { endpointsOf, type ConsoleConfig } from "./config";

export const SCOPE = "openid profile email";
export const CALLBACK_PATH = "/auth/callback/";
// The redirect-loop guards: timestamps only, never a token.
// lastRedirect: the last redirect to the issuer, cleared once /api/v1/me
// answers (a reload after a sign-in still works).
export const LAST_REDIRECT_KEY = "jazo.console.lastRedirect";
// lastSessionLoss: the last session loss that sent the person back to the
// issuer, never cleared by /api/v1/me (only by « Réessayer »): a session that
// keeps falling right after a sign-in shows the error page.
export const LAST_SESSION_LOSS_KEY = "jazo.console.lastSessionLoss";
export const REDIRECT_GUARD_MS = 30_000;
// Before a request, an access token with less than this left is renewed.
export const RENEW_MARGIN_SECONDS = 5;
const MAX_RETURN_PATH = 2048;

// browserSessionStorage is the only door to the session storage of the
// browser: the PKCE state of oidc-client-ts for the round trip to the issuer,
// and the timestamp of the last redirect. Never a token.
export function browserSessionStorage(): Storage {
  // eslint-disable-next-line no-restricted-globals -- PKCE state and redirect timestamp only (D36)
  return sessionStorage;
}

// managerSettings are the settings of oidc-client-ts for cfg, the console
// being served at origin; stateStorage keeps the PKCE state only.
export function managerSettings(cfg: ConsoleConfig, origin: string, stateStorage: Storage): UserManagerSettings {
  return {
    authority: cfg.issuer,
    metadata: endpointsOf(cfg.issuer),
    client_id: cfg.clientId,
    redirect_uri: origin + CALLBACK_PATH,
    post_logout_redirect_uri: origin + "/",
    response_type: "code",
    response_mode: "query",
    scope: SCOPE,
    disablePKCE: false,
    loadUserInfo: false,
    automaticSilentRenew: false,
    monitorSession: false,
    revokeTokensOnSignout: false,
    includeIdTokenInSilentRenew: false,
    userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    stateStore: new WebStorageStateStore({ store: stateStorage }),
  };
}

// createUserManager builds the redirect and post-logout URIs on origin, by
// default window.location.origin: the browser's serialisation (no :443),
// which Keycloak compares as a string with what JAZO_CONSOLE_ORIGIN
// registered (secrets.Vars, client jazo-console).
export function createUserManager(
  cfg: ConsoleConfig,
  origin: string = window.location.origin,
  stateStorage: Storage = browserSessionStorage(),
): UserManager {
  return new UserManager(managerSettings(cfg, origin, stateStorage));
}

// safeReturnPath keeps raw only when it is a path of the console itself
// (relative, same origin, not the callback); "/" otherwise.
export function safeReturnPath(raw: unknown, origin: string): string {
  if (typeof raw !== "string" || raw.length > MAX_RETURN_PATH || !raw.startsWith("/") || raw.startsWith("//") || raw.includes("\\")) {
    return "/";
  }
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c < 0x20 || c === 0x7f) {
      return "/";
    }
  }
  let u: URL;
  try {
    u = new URL(raw, origin);
  } catch {
    return "/";
  }
  if (u.origin !== origin || u.pathname.startsWith(CALLBACK_PATH)) {
    return "/";
  }
  return u.pathname + u.search + u.hash;
}

// RedirectGuard allows one redirect to the issuer per REDIRECT_GUARD_MS until
// a session is confirmed (GET /api/v1/me answered): two redirects closer than
// that without a working session in between are a loop.
export type RedirectGuard = {
  // tryRedirect records a redirect and reports whether it may happen.
  tryRedirect(): boolean;
  // confirm forgets the last redirect: the session works.
  confirm(): void;
};

export function redirectGuard(storage: Storage, now: () => number = Date.now): RedirectGuard {
  return timestampGuard(storage, LAST_REDIRECT_KEY, now);
}

// sessionLossGuard allows one re-login after a session loss per
// REDIRECT_GUARD_MS; confirm is called by « Réessayer » only.
export function sessionLossGuard(storage: Storage, now: () => number = Date.now): RedirectGuard {
  return timestampGuard(storage, LAST_SESSION_LOSS_KEY, now);
}

function timestampGuard(storage: Storage, key: string, now: () => number): RedirectGuard {
  return {
    tryRedirect() {
      const t = now();
      const last = Number(storage.getItem(key));
      if (Number.isFinite(last) && last > 0 && t >= last && t - last < REDIRECT_GUARD_MS) {
        return false;
      }
      storage.setItem(key, String(t));
      return true;
    },
    confirm() {
      storage.removeItem(key);
    },
  };
}

// beginSignIn sends the browser to the issuer, returnPath travelling in the
// OIDC state; "loop" (and no redirect) when the guard refuses.
export async function beginSignIn(manager: UserManager, guard: RedirectGuard, returnPath: string): Promise<"redirecting" | "loop"> {
  if (!guard.tryRedirect()) {
    return "loop";
  }
  await manager.signinRedirect({ url_state: returnPath });
  return "redirecting";
}

// Session is what the API client needs from the sign-in.
export type Session = {
  // token is the access token, renewed first when it is about to expire;
  // null when there is none and it cannot be renewed.
  token(): Promise<string | null>;
  // renew makes one renewal by refresh token (concurrent callers share it)
  // and gives the new access token, or null when the renewal is refused.
  renew(): Promise<string | null>;
};

export function createSession(manager: UserManager): Session {
  let inFlight: Promise<string | null> | null = null;
  const renew = (): Promise<string | null> => {
    if (!inFlight) {
      inFlight = (async () => {
        const user = await manager.getUser();
        // Never the iframe renewal of the library: a refresh token or nothing.
        if (!user?.refresh_token) {
          return null;
        }
        try {
          const next: User | null = await manager.signinSilent();
          return next?.access_token ?? null;
        } catch {
          // A store refusing to forget the user is still a refused renewal.
          await manager.removeUser().catch(() => undefined);
          return null;
        }
      })().finally(() => {
        inFlight = null;
      });
    }
    return inFlight;
  };
  return {
    async token() {
      const user = await manager.getUser();
      if (!user) {
        return null;
      }
      if (user.expires_in === undefined || user.expires_in > RENEW_MARGIN_SECONDS) {
        return user.access_token;
      }
      return renew();
    },
    renew,
  };
}

// reloadOnRestore reloads the page when the browser restores it from its
// back/forward cache (pageshow with persisted): the restored page is the one
// left at the sign-out or at a session loss, emptied but still holding the
// running scripts of the previous person; the reload goes back through the
// issuer. It returns the function that removes the listener.
export function reloadOnRestore(target: Pick<Window, "addEventListener" | "removeEventListener">, reload: () => void): () => void {
  const onPageShow = (event: PageTransitionEvent) => {
    if (event.persisted) {
      reload();
    }
  };
  target.addEventListener("pageshow", onPageShow);
  return () => target.removeEventListener("pageshow", onPageShow);
}
