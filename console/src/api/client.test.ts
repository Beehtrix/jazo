// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Session } from "@/auth/manager";

import { apiFetch, bindSession } from "./client";
import { ApiError } from "./errors";

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

const unauthenticated = () => json(401, { error: { code: "unauthenticated", message: "jeton invalide" } });

let fetchMock: ReturnType<typeof vi.fn<typeof fetch>>;
let renew: ReturnType<typeof vi.fn<() => Promise<string | null>>>;
let lost: ReturnType<typeof vi.fn<() => void>>;

function bind(token: string | null = "t1", renewed: string | null = "t2") {
  renew = vi.fn<() => Promise<string | null>>(async () => renewed);
  lost = vi.fn<() => void>();
  const session: Session = { token: async () => token, renew };
  bindSession({ session, onSessionLost: lost });
}

function authOf(call: number): string | undefined {
  const init = fetchMock.mock.calls[call]?.[1] as RequestInit | undefined;
  return (init?.headers as Record<string, string> | undefined)?.Authorization;
}

beforeEach(() => {
  fetchMock = vi.fn<typeof fetch>();
  vi.stubGlobal("fetch", fetchMock);
  bind();
});

afterEach(() => {
  bindSession(null);
  vi.unstubAllGlobals();
});

describe("apiFetch", () => {
  it("sends the path normalised, on the origin of the console", async () => {
    fetchMock.mockResolvedValueOnce(json(200, {}));
    await apiFetch("/api/v1/tenants/./equipe-a/keys?x=1");
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/tenants/equipe-a/keys?x=1");
    fetchMock.mockResolvedValueOnce(json(200, {}));
    await apiFetch(`${window.location.origin}/api/v1/me`);
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/v1/me");
  });

  it("sends the access token and reads the JSON answer", async () => {
    fetchMock.mockResolvedValueOnce(json(200, { version: "1.2.3" }));
    expect(await apiFetch<{ version: string }>("/api/v1/version")).toEqual({ version: "1.2.3" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0]?.[0]).toBe("/api/v1/version");
    expect(authOf(0)).toBe("Bearer t1");
    const init = fetchMock.mock.calls[0]?.[1] as RequestInit;
    expect(init.method).toBe("GET");
    expect(init.credentials).toBe("omit");
    expect(init.body).toBeUndefined();
  });

  it("sends a JSON body", async () => {
    fetchMock.mockResolvedValueOnce(json(201, { name: "equipe-c" }));
    await apiFetch("/api/v1/tenants", { method: "POST", body: { name: "equipe-c" } });
    const init = fetchMock.mock.calls[0]?.[1] as RequestInit;
    expect(init.method).toBe("POST");
    expect(init.body).toBe('{"name":"equipe-c"}');
    expect((init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
  });

  it("on a 401, renews once and sends a GET again with the new token", async () => {
    fetchMock.mockResolvedValueOnce(unauthenticated()).mockResolvedValueOnce(json(200, { ok: true }));
    expect(await apiFetch("/api/v1/tenants")).toEqual({ ok: true });
    expect(renew).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(authOf(1)).toBe("Bearer t2");
    expect(lost).not.toHaveBeenCalled();
  });

  it.each(["POST", "PATCH", "DELETE"] as const)("on a 401, renews but never sends a %s again", async (method) => {
    fetchMock.mockResolvedValue(unauthenticated());
    const err = await apiFetch("/api/v1/tenants/equipe-a", { method, body: method === "DELETE" ? undefined : {} }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe("unauthenticated");
    expect((err as ApiError).message).toContain("recommencez");
    expect(renew).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(lost).not.toHaveBeenCalled();
  });

  it("goes back to the sign-in when the renewal is refused", async () => {
    bind("t1", null);
    fetchMock.mockResolvedValue(unauthenticated());
    await expect(apiFetch("/api/v1/me")).rejects.toMatchObject({ status: 401, code: "unauthenticated" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(lost).toHaveBeenCalledTimes(1);
  });

  it("goes back to the sign-in after a second 401, without a second renewal", async () => {
    fetchMock.mockResolvedValue(unauthenticated());
    await expect(apiFetch("/api/v1/me")).rejects.toMatchObject({ code: "unauthenticated" });
    expect(renew).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(lost).toHaveBeenCalledTimes(1);
  });

  it("goes back to the sign-in without calling the API when there is no token", async () => {
    bind(null);
    await expect(apiFetch("/api/v1/me")).rejects.toMatchObject({ code: "unauthenticated" });
    expect(fetchMock).not.toHaveBeenCalled();
    expect(lost).toHaveBeenCalledTimes(1);
  });

  it("gives the code and the message of a JSON error", async () => {
    fetchMock.mockResolvedValueOnce(json(503, { error: { code: "backend_unavailable", message: "Loki est injoignable" } }));
    await expect(apiFetch("/api/v1/audit")).rejects.toMatchObject({ status: 503, code: "backend_unavailable", message: "Loki est injoignable" });
  });

  it.each([
    ["a non-JSON success", () => new Response("<html>proxy</html>", { status: 200, headers: { "Content-Type": "text/html" } })],
    ["a non-JSON error", () => new Response("no healthy upstream", { status: 503, headers: { "Content-Type": "text/plain" } })],
    ["an unreadable JSON", () => new Response("{", { status: 200, headers: { "Content-Type": "application/json" } })],
    ["an unknown error code", () => json(500, { error: { code: "boom", message: "x" } })],
  ])("turns %s into an internal ApiError", async (_name, answer) => {
    fetchMock.mockResolvedValueOnce(answer());
    const err = await apiFetch("/api/v1/version").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe("internal");
  });

  it("turns a network failure into an internal ApiError of status 0", async () => {
    fetchMock.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await expect(apiFetch("/api/v1/version")).rejects.toMatchObject({ status: 0, code: "internal" });
  });

  it.each([
    "/console-config.json",
    "https://evil.example/api/v1/me",
    "/api/v1/../x",
    "/api/v1/%2e%2e/x",
    "/api/v1/%2E./x",
    "/api/v1/.%2e/x",
    "//evil.example/api/v1/",
    "/api/v1\\..\\x",
  ])("refuses the path %s", async (path) => {
    await expect(apiFetch(path)).rejects.toThrow();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
