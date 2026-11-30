// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Public configuration of the console (D39), served by jazo-api without a
// token: addresses and the version only. The console derives the Keycloak
// endpoints from the issuer: it never reads a discovery document.

export type ConsoleConfig = {
  issuer: string;
  clientId: string;
  grafanaUrl: string;
  version: string;
};

export type IssuerEndpoints = {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  end_session_endpoint: string;
};

// endpointsOf gives the endpoints Keycloak serves under a realm issuer
// (<issuer>/protocol/openid-connect/...), which the fake issuer of
// jazo-api-dev serves too.
export function endpointsOf(issuer: string): IssuerEndpoints {
  const base = issuer.replace(/\/+$/, "") + "/protocol/openid-connect/";
  return {
    issuer,
    authorization_endpoint: base + "auth",
    token_endpoint: base + "token",
    end_session_endpoint: base + "logout",
  };
}

// parseConfig checks the shape of /console-config.json: four strings, the
// issuer an https URL.
export function parseConfig(raw: unknown): ConsoleConfig {
  if (typeof raw !== "object" || raw === null) {
    throw new Error("configuration de la console illisible");
  }
  const o = raw as Record<string, unknown>;
  const out: Record<string, string> = {};
  for (const k of ["issuer", "clientId", "grafanaUrl", "version"] as const) {
    const v = o[k];
    if (typeof v !== "string" || (k !== "version" && v === "")) {
      throw new Error(`configuration de la console : champ ${k} manquant`);
    }
    out[k] = v;
  }
  let issuer: URL;
  try {
    issuer = new URL(out.issuer ?? "");
  } catch {
    throw new Error("configuration de la console : émetteur invalide");
  }
  if (issuer.protocol !== "https:") {
    throw new Error("configuration de la console : l'émetteur doit être en https");
  }
  return out as ConsoleConfig;
}

// loadConfig reads /console-config.json from the origin of the console.
export async function loadConfig(fetchImpl: typeof fetch = fetch): Promise<ConsoleConfig> {
  const res = await fetchImpl("/console-config.json", { cache: "no-cache", credentials: "omit" });
  if (!res.ok) {
    throw new Error(`configuration de la console indisponible (${res.status})`);
  }
  return parseConfig(await res.json());
}
