// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import type { ReactNode } from "react";

import { useAuth } from "@/auth/AuthProvider";
import { hasAnyRole } from "@/lib/roles";

import { Nav } from "./Nav";
import { UserMenu } from "./UserMenu";

function Centered({ children }: { children: ReactNode }) {
  return <main className="mx-auto max-w-xl px-6 py-16">{children}</main>;
}

// Shell is the frame of every screen: the sign-in states, the page « Aucun
// droit sur cette console », or the navigation, the user and the version
// around the screen. A screen is rendered (and calls the API) only once the
// person is signed in with a role.
export function Shell({ children }: { children: ReactNode }) {
  const auth = useAuth();
  if (auth.status === "loading") {
    return (
      <Centered>
        <p role="status" className="text-slate-700">
          Connexion en cours…
        </p>
      </Centered>
    );
  }
  if (auth.status === "leaving") {
    // Nothing of the person stays on screen while the browser goes to the issuer.
    return (
      <Centered>
        <p role="status" className="text-slate-700">
          Redirection vers le service de connexion…
        </p>
      </Centered>
    );
  }
  if (auth.status === "error" || !auth.me) {
    return (
      <Centered>
        <h1 className="text-2xl font-semibold">Connexion impossible</h1>
        <p role="alert" className="mt-4 text-slate-800">
          {auth.message ?? "La connexion n'a pas abouti."}
        </p>
        <button type="button" onClick={auth.retry} className="mt-6 rounded bg-blue-700 px-4 py-2 text-white hover:bg-blue-800">
          Réessayer
        </button>
      </Centered>
    );
  }
  const me = auth.me;
  const footer = (
    <footer className="border-t border-slate-200 px-6 py-3 text-xs text-slate-600">Plateforme JAZO, version {auth.config?.version ?? "inconnue"}</footer>
  );
  if (!hasAnyRole(me)) {
    return (
      <div className="flex min-h-screen flex-col">
        <header className="flex justify-end border-b border-slate-200 bg-white px-6 py-3">
          <UserMenu me={me} onSignOut={auth.signOut} />
        </header>
        <Centered>
          <h1 className="text-2xl font-semibold">Aucun droit sur cette console</h1>
          <p className="mt-4 text-slate-800">
            Votre compte n&apos;a aucun rôle sur la plateforme ni sur un locataire. Demandez à un administrateur de la plateforme de vous ajouter à
            une équipe.
          </p>
        </Centered>
        <div className="mt-auto">{footer}</div>
      </div>
    );
  }
  return (
    <div className="flex min-h-screen">
      <Nav me={me} />
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex justify-end border-b border-slate-200 bg-white px-6 py-3">
          <UserMenu me={me} onSignOut={auth.signOut} />
        </header>
        <main className="flex-1 px-6 py-6">{children}</main>
        {footer}
      </div>
    </div>
  );
}
