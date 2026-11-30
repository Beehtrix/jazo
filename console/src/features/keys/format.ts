// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// What the key screens share: the types of the API for a key, and the words
// that describe one. Never a key value: it lives in the creation dialog only.
import type { components, paths } from "@/api/schema";

export type Key = components["schemas"]["Key"];
export type KeyListAnswer = paths["/api/v1/tenants/{tenant}/keys"]["get"]["responses"]["200"]["content"]["application/json"];
export type KeyRevoked = paths["/api/v1/tenants/{tenant}/keys/{key}"]["delete"]["responses"]["200"]["content"]["application/json"];

const phases: Record<Key["phase"], string> = {
  Ready: "Prête",
  NotReady: "Non émise",
  Pending: "En attente",
  Deleting: "Révocation en cours",
};

export function keyPhaseText(phase: string): string {
  return phases[phase as Key["phase"]] ?? phase;
}

// isFinalKeyPhase: Pending and Deleting change without anyone acting.
export function isFinalKeyPhase(phase: string): boolean {
  return phase === "Ready" || phase === "NotReady";
}

// platformKeyText names a key the platform needs, whose revocation the API
// refuses (409) to every role: default-admin of the tenant default (the
// installer's, jazo upgrade needs it), and chat of the tenant chat (the key
// of the chat interface, controlled by its tenant). null for any other key.
export function platformKeyText(tenant: string, key: string): string | null {
  if (tenant === "default" && key === "default-admin") {
    return "clé de l'installeur";
  }
  if (tenant === "chat" && key === "chat") {
    return "clé de l'interface de chat";
  }
  return null;
}
