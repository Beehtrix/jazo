// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The only way the console calls jazo-api: same origin, /api/v1 only, the
// access token of the session in memory. A 401 leads to one renewal; only a
// GET is then sent again, never a write (POST, PATCH, DELETE): the person
// does it again herself.
import type { Session } from "@/auth/manager";

import { ApiError, errorFromResponse, isJSON, unexpectedAnswer } from "./errors";
import type { paths } from "./schema";

export type Me = paths["/api/v1/me"]["get"]["responses"]["200"]["content"]["application/json"];

export type Method = "GET" | "POST" | "PATCH" | "DELETE";

export type ApiInit = { method?: Method; body?: unknown; signal?: AbortSignal };

// SessionBinding is given by the AuthProvider: the session, and what to do
// when it is gone (back to the sign-in).
export type SessionBinding = { session: Session; onSessionLost(): void };

let binding: SessionBinding | null = null;

export function bindSession(b: SessionBinding | null): void {
  binding = b;
}

const API_PREFIX = "/api/v1/";

function sessionLost(): ApiError {
  return new ApiError(401, "unauthenticated", "Votre session a pris fin : reconnexion en cours.");
}

async function send(path: string, method: Method, init: ApiInit, token: string): Promise<Response> {
  const headers: Record<string, string> = { Accept: "application/json", Authorization: `Bearer ${token}` };
  if (init.body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  try {
    return await fetch(path, {
      method,
      headers,
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init.signal,
      credentials: "omit",
      cache: "no-store",
      redirect: "error",
    });
  } catch (err) {
    if (init.signal?.aborted) {
      throw err;
    }
    throw new ApiError(0, "internal", "L'API est injoignable.");
  }
}

// apiPath resolves path on the origin of the console, as the browser will
// (dot segments, encoded ones included, are removed), and gives the path to
// send; it refuses another origin or anything outside API_PREFIX.
function apiPath(path: string): string {
  const origin = window.location.origin;
  let u: URL | null = null;
  try {
    u = path.includes("\\") ? null : new URL(path, origin);
  } catch {
    u = null;
  }
  if (!u || u.origin !== origin || !u.pathname.startsWith(API_PREFIX)) {
    throw new Error(`chemin hors de ${API_PREFIX} : ${path}`);
  }
  return u.pathname + u.search;
}

export async function apiFetch<T>(path: string, init: ApiInit = {}): Promise<T> {
  const target = apiPath(path);
  const method = init.method ?? "GET";
  const b = binding;
  if (!b) {
    throw sessionLost();
  }
  const token = await b.session.token();
  if (!token) {
    b.onSessionLost();
    throw sessionLost();
  }
  let res = await send(target, method, init, token);
  if (res.status === 401) {
    const renewed = await b.session.renew();
    if (!renewed) {
      b.onSessionLost();
      throw sessionLost();
    }
    if (method !== "GET") {
      // The API refused the write before doing anything: it is not sent again.
      throw new ApiError(401, "unauthenticated", "Votre session a été renouvelée et l'action n'a pas été effectuée : recommencez-la.");
    }
    res = await send(target, method, init, renewed);
    if (res.status === 401) {
      b.onSessionLost();
      throw sessionLost();
    }
  }
  if (!res.ok) {
    throw await errorFromResponse(res);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  if (!isJSON(res)) {
    throw unexpectedAnswer(res.status);
  }
  try {
    return (await res.json()) as T;
  } catch {
    throw unexpectedAnswer(res.status);
  }
}
