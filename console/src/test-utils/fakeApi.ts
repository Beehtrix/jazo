// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// A fake of apiFetch for the tests of the screens: answers by "METHOD path"
// (the query string included), a record of every call. Not shipped: imported
// by tests only.
import type { ApiInit, Me } from "@/api/client";
import { ApiError, type ErrorCode } from "@/api/errors";
import type { components } from "@/api/schema";

export type Tenant = components["schemas"]["Tenant"];
export type Model = components["schemas"]["Model"];
export type Key = components["schemas"]["Key"];

export type Call = { method: string; path: string; body?: unknown };

type Handler = (call: Call) => unknown | Promise<unknown>;

export type FakeApi = {
  calls: Call[];
  // on sets the answer of "METHOD path": a value, or a function of the call
  // (which may throw an ApiError, or return a promise kept pending). A route
  // ending with "*" answers every path that starts with what precedes it
  // (a query string that holds the time, for instance), when no exact route
  // does.
  on(route: string, answer: unknown): void;
  fetch<T>(path: string, init?: ApiInit): Promise<T>;
  // count gives the number of calls of "METHOD path".
  count(route: string): number;
  reset(): void;
};

export function createFakeApi(): FakeApi {
  const routes = new Map<string, Handler>();
  const api: FakeApi = {
    calls: [],
    on(route, answer) {
      routes.set(route, typeof answer === "function" ? (answer as Handler) : () => answer);
    },
    async fetch<T>(path: string, init: ApiInit = {}): Promise<T> {
      const call: Call = { method: init.method ?? "GET", path, body: init.body };
      api.calls.push(call);
      const route = `${call.method} ${path}`;
      const h = routes.get(route) ?? Array.from(routes).find(([r]) => r.endsWith("*") && route.startsWith(r.slice(0, -1)))?.[1];
      if (!h) {
        throw new ApiError(404, "not_found", "Introuvable.");
      }
      return (await h(call)) as T;
    },
    count(route) {
      return api.calls.filter((c) => `${c.method} ${c.path}` === route).length;
    },
    reset() {
      routes.clear();
      api.calls = [];
    },
  };
  return api;
}

export function apiError(status: number, code: ErrorCode, message: string): () => never {
  return () => {
    throw new ApiError(status, code, message);
  };
}

export function tenant(over: Partial<Tenant> & { name: string }): Tenant {
  return {
    displayName: "",
    gpuQuota: "",
    tokenQuotaPerMonth: 0,
    allowedModels: ["chat-default"],
    ready: true,
    quotaExceeded: false,
    usage: { month: "2026-11", tokens: 0 },
    ...over,
  };
}

// model is a shared instance of qwen2.5-0.5b-instruct, running, unless over.
export function model(over: Partial<Model> & { name: string }): Model {
  return {
    model: "qwen2.5-0.5b-instruct",
    servedName: "qwen2.5-0.5b-instruct",
    tenant: "",
    shared: true,
    runtime: "llamacpp",
    gpu: { fraction: "", count: 0 },
    aliases: [],
    replicas: { min: 1, max: 1, ready: 1 },
    phase: "Running",
    aliasConflict: false,
    managed: false,
    ...over,
  };
}

export type AuditEntry = components["schemas"]["AuditEntry"];
export type Erasure = components["schemas"]["Erasure"];

// entry is a successful call of app-web on equipe-a, unless over.
export function entry(over: Partial<AuditEntry> = {}): AuditEntry {
  return {
    time: "2026-11-15T09:30:00Z",
    id: "chatcmpl-1",
    tenant: "equipe-a",
    key: "tenant-equipe-a/app-web",
    model: "chat-default",
    served_model: "qwen2.5-0.5b-instruct",
    backend: "jazo-models-qwen2-5-0-5b",
    call_type: "acompletion",
    prompt_tokens: 40,
    completion_tokens: 25,
    latency_ms: 1250,
    status: "success",
    ...over,
  };
}

export function key(name: string, phase: Key["phase"] = "Ready"): Key {
  return { name, phase, createdAt: "2026-11-02T10:30:00Z" };
}

export const admin: Me = { subject: "s-admin", username: "admin", platformAdmin: true, tenants: [] };
export const chefA: Me = { subject: "s-chef", username: "chef-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "tenant-admin" }] };
export const lecteurA: Me = { subject: "s-lect", username: "lecteur-a", platformAdmin: false, tenants: [{ name: "equipe-a", role: "viewer" }] };

export function authOf(me: Me) {
  return { status: "authenticated" as const, me, signOut: () => undefined, retry: () => undefined };
}
