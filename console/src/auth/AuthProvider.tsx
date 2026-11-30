// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useRouter } from "next/navigation";
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import type { UserManager } from "oidc-client-ts";

import { apiFetch, bindSession, type Me } from "@/api/client";
import { ApiError } from "@/api/errors";

import { completeSignIn } from "./callback";
import { loadConfig, type ConsoleConfig } from "./config";
import {
  CALLBACK_PATH,
  beginSignIn,
  browserSessionStorage,
  createSession,
  createUserManager,
  redirectGuard,
  reloadOnRestore,
  sessionLossGuard,
  type RedirectGuard,
} from "./manager";

// leaving: the console is going to the issuer (sign-out or session loss);
// nothing of the person is shown nor kept any more.
export type AuthStatus = "loading" | "authenticated" | "leaving" | "error";

export type Auth = {
  status: AuthStatus;
  me?: Me;
  config?: ConsoleConfig;
  // message of the error state, shown with « Réessayer ».
  message?: string;
  signOut(): void;
  retry(): void;
};

const loopMessage = "La connexion a échoué plusieurs fois de suite : elle n'est pas relancée d'elle-même.";

const AuthContext = createContext<Auth | null>(null);

export function useAuth(): Auth {
  const auth = useContext(AuthContext);
  if (!auth) {
    throw new Error("useAuth hors de AuthProvider");
  }
  return auth;
}

function currentPath(): string {
  return window.location.pathname + window.location.search + window.location.hash;
}

// guard bounds the redirects to the issuer (cleared once /me answers),
// lossGuard the re-logins after a session loss (cleared by « Réessayer » only).
type Runtime = { manager: UserManager; guard: RedirectGuard; lossGuard: RedirectGuard; config: ConsoleConfig };

type State = { status: AuthStatus; me?: Me; config?: ConsoleConfig; message?: string };

// AuthProvider signs the person in on load (the issuer brings her back
// without a choice page while its session lives), completes the return on
// /auth/callback/, reads /api/v1/me, and sends her back to the issuer when the
// session falls (at most once per 30 s, else an error page).
export function AuthProvider({ children }: { children: ReactNode }) {
  const router = useRouter();
  const [state, setState] = useState<State>({ status: "loading" });
  const runtime = useRef<Runtime | null>(null);
  const started = useRef(false);
  const leaving = useRef(false);

  // clearScreen drops all the console shows and holds of the person before
  // the browser leaves the page (final review I1): me, and, as Shell then
  // renders no screen, every screen with the answers of the API kept in its
  // state (useApi: the only request cache of the console). flushSync commits
  // it to the DOM at once, so that a page kept in the back/forward cache is
  // empty.
  const clearScreen = useCallback(() => {
    flushSync(() => setState({ status: "leaving" }));
  }, []);

  // redirect sends the browser to the issuer; the caller has set leaving.
  const redirect = useCallback(async (rt: Runtime, returnPath: string) => {
    try {
      if ((await beginSignIn(rt.manager, rt.guard, returnPath)) === "loop") {
        leaving.current = false;
        setState({ status: "error", config: rt.config, message: loopMessage });
      }
    } catch {
      leaving.current = false;
      setState({ status: "error", config: rt.config, message: "Le service de connexion est injoignable." });
    }
  }, []);

  const signIn = useCallback(
    async (rt: Runtime, returnPath: string) => {
      if (leaving.current) {
        return;
      }
      leaving.current = true;
      await redirect(rt, returnPath);
    },
    [redirect],
  );

  const start = useCallback(async () => {
    let config: ConsoleConfig;
    try {
      config = await loadConfig();
    } catch {
      setState({ status: "error", message: "La configuration de la console est indisponible." });
      return;
    }
    const origin = window.location.origin;
    const manager = createUserManager(config, origin);
    const storage = browserSessionStorage();
    const rt: Runtime = { manager, guard: redirectGuard(storage), lossGuard: sessionLossGuard(storage), config };
    runtime.current = rt;
    bindSession({
      session: createSession(manager),
      onSessionLost: () => {
        // Single flight: the requests in flight when the session falls all
        // see it (they share one renewal); the first one decides, the others
        // find leaving already set, synchronously, and do nothing.
        if (leaving.current) {
          return;
        }
        leaving.current = true;
        // A session that falls again less than 30 s after the last loss
        // (an API refusing the tokens the issuer keeps giving) is a loop.
        if (!rt.lossGuard.tryRedirect()) {
          // No redirect: the error page, from which « Se déconnecter » and
          // « Réessayer » still work.
          leaving.current = false;
          bindSession(null);
          setState({ status: "error", config, message: loopMessage });
          return;
        }
        // The screen is emptied and the user forgotten first; a store
        // refusing it still redirects (leaving is set: nothing else would).
        clearScreen();
        const leave = () => redirect(rt, currentPath());
        void manager.removeUser().then(leave, leave);
      },
    });

    let returnPath: string | null = null;
    if (window.location.pathname.startsWith(CALLBACK_PATH)) {
      const r = await completeSignIn(manager, window.location.href, origin);
      if (r.kind === "error") {
        setState({ status: "error", config, message: r.message });
        return;
      }
      returnPath = r.returnPath;
    } else if (!(await manager.getUser())) {
      await signIn(rt, currentPath());
      return;
    }
    try {
      const me = await apiFetch<Me>("/api/v1/me");
      rt.guard.confirm();
      setState({ status: "authenticated", me, config });
      if (returnPath !== null) {
        router.replace(returnPath);
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "unauthenticated") {
        return; // back to the sign-in (onSessionLost), or the loop error
      }
      const detail = err instanceof ApiError ? ` ${err.message}` : "";
      setState({ status: "error", config, message: `La console n'a pas pu lire votre identité.${detail}` });
    }
  }, [router, redirect, signIn, clearScreen]);

  useEffect(() => {
    if (started.current) {
      return;
    }
    started.current = true;
    void start();
  }, [start]);

  // A page restored from the back/forward cache reloads (and signs in again).
  useEffect(() => reloadOnRestore(window, () => window.location.reload()), []);

  const signOut = useCallback(() => {
    const rt = runtime.current;
    if (!rt || leaving.current) {
      return;
    }
    leaving.current = true;
    bindSession(null);
    clearScreen();
    void rt.manager.signoutRedirect().catch(() => {
      leaving.current = false;
      setState({ status: "error", config: rt.config, message: "Le service de connexion est injoignable : la déconnexion n'a pas abouti." });
    });
  }, [clearScreen]);

  // retry is a deliberate action of the person: it starts a new sign-in
  // whatever the guard holds, back to the screen she was on (the home page
  // after a failed return from the issuer).
  const retry = useCallback(() => {
    const rt = runtime.current;
    if (!rt) {
      window.location.reload();
      return;
    }
    rt.guard.confirm();
    rt.lossGuard.confirm();
    leaving.current = false;
    const path = window.location.pathname.startsWith(CALLBACK_PATH) ? "/" : currentPath();
    void signIn(rt, path);
  }, [signIn]);

  return <AuthContext.Provider value={{ ...state, signOut, retry }}>{children}</AuthContext.Provider>;
}
