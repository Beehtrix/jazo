// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { apiError, createFakeApi } from "@/test-utils/fakeApi";

import { useApi } from "./hooks";

const api = createFakeApi();
vi.mock("./client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

beforeEach(() => {
  api.reset();
});

describe("useApi", () => {
  it("keeps the last good data of the same path when a re-read fails, with the error", async () => {
    api.on("GET /api/v1/x", { v: 1 });
    const { result } = renderHook(() => useApi<{ v: number }>("/api/v1/x"));
    await waitFor(() => expect(result.current.data).toEqual({ v: 1 }));
    api.on("GET /api/v1/x", apiError(503, "backend_unavailable", "Indisponible."));
    act(() => result.current.reload());
    await waitFor(() => expect(result.current.error?.message).toBe("Indisponible."));
    expect(result.current.data).toEqual({ v: 1 });
    expect(result.current.loading).toBe(false);
  });

  it("gives no data for another path that fails", async () => {
    api.on("GET /api/v1/x", { v: 1 });
    api.on("GET /api/v1/y", apiError(404, "not_found", "Introuvable."));
    const { result, rerender } = renderHook(({ p }) => useApi<{ v: number }>(p), { initialProps: { p: "/api/v1/x" } });
    await waitFor(() => expect(result.current.data).toEqual({ v: 1 }));
    rerender({ p: "/api/v1/y" });
    await waitFor(() => expect(result.current.error?.code).toBe("not_found"));
    expect(result.current.data).toBeUndefined();
  });

  it.each([
    [401, "unauthenticated"],
    [403, "forbidden"],
    [404, "not_found"],
  ] as const)("drops the data when a re-read answers %i (the caller may not read it, or it is gone)", async (status, code) => {
    api.on("GET /api/v1/x", { v: 1 });
    const { result } = renderHook(() => useApi<{ v: number }>("/api/v1/x"));
    await waitFor(() => expect(result.current.data).toEqual({ v: 1 }));
    api.on("GET /api/v1/x", apiError(status, code, "Refusé."));
    act(() => result.current.reload());
    await waitFor(() => expect(result.current.error?.code).toBe(code));
    expect(result.current.data).toBeUndefined();
  });

  it.each([
    [0, "internal"],
    [500, "internal"],
    [503, "backend_unavailable"],
  ] as const)("keeps the data when a re-read fails with %i (a passing failure)", async (status, code) => {
    api.on("GET /api/v1/x", { v: 1 });
    const { result } = renderHook(() => useApi<{ v: number }>("/api/v1/x"));
    await waitFor(() => expect(result.current.data).toEqual({ v: 1 }));
    api.on("GET /api/v1/x", apiError(status, code, "Passager."));
    act(() => result.current.reload());
    await waitFor(() => expect(result.current.error?.code).toBe(code));
    expect(result.current.data).toEqual({ v: 1 });
  });
});
