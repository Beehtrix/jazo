// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The return from the issuer on /auth/callback/: a code and a known state
// give a session, anything else (error=, unknown or expired state, missing
// code) an error state shown with « Réessayer », never a blank page.
import type { UserManager } from "oidc-client-ts";

import { safeReturnPath } from "./manager";

export type CallbackResult = { kind: "ok"; returnPath: string } | { kind: "error"; message: string };

const errorMessages: Record<string, string> = {
  access_denied: "La connexion a été refusée.",
  login_required: "La connexion est nécessaire.",
  temporarily_unavailable: "Le service de connexion est momentanément indisponible.",
  server_error: "Le service de connexion a rencontré une erreur.",
};

const unknownState = "Cette réponse de connexion est inconnue ou a expiré.";
const notCompleted = "La connexion n'a pas pu être terminée.";

// isUnknownState tells the errors of oidc-client-ts on a state it does not
// hold from the others (token endpoint unreachable, refused code...).
function isUnknownState(err: unknown): boolean {
  return err instanceof Error && /no matching state|no state in response/i.test(err.message);
}

function messageOf(code: string): string {
  const known = errorMessages[code];
  if (known) {
    return known;
  }
  // The code comes from the address bar: shown only when it looks like one.
  return /^[a-z_]{1,64}$/.test(code) ? `La connexion n'a pas abouti (${code}).` : "La connexion n'a pas abouti.";
}

// The parameters of the issuer's answer, removed from the address bar once
// read (a code is single-use and PKCE-bound, but has no business staying in
// the history or in a screenshot).
const callbackParams = ["code", "state", "session_state", "iss", "error", "error_description", "error_uri"];

function clearCallbackParams(): void {
  try {
    const u = new URL(window.location.href);
    for (const p of callbackParams) {
      u.searchParams.delete(p);
    }
    window.history.replaceState(window.history.state, "", u.pathname + u.search + u.hash);
  } catch {
    // Nothing better to do: the page shows its state anyway.
  }
}

// completeSignIn processes href, the callback address, for a console served
// at origin; whatever the outcome, the answer's parameters then leave the
// address bar.
export async function completeSignIn(manager: UserManager, href: string, origin: string): Promise<CallbackResult> {
  try {
    return await processCallback(manager, href, origin);
  } finally {
    clearCallbackParams();
  }
}

async function processCallback(manager: UserManager, href: string, origin: string): Promise<CallbackResult> {
  const params = new URL(href).searchParams;
  const error = params.get("error");
  if (error !== null) {
    // Drop the stored state of this attempt, if any; the message stays the
    // one of the error.
    await manager.signinRedirectCallback(href).catch(() => undefined);
    return { kind: "error", message: messageOf(error) };
  }
  if (!params.get("code") || !params.get("state")) {
    return { kind: "error", message: unknownState };
  }
  try {
    const user = await manager.signinRedirectCallback(href);
    return { kind: "ok", returnPath: safeReturnPath(user.url_state, origin) };
  } catch (err) {
    return { kind: "error", message: isUnknownState(err) ? unknownState : notCompleted };
  }
}
