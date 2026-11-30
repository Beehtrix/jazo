// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ApiError } from "@/api/errors";

import { useSubmit } from "./useSubmit";

describe("useSubmit", () => {
  it("runs one write at a time and reports it pending", async () => {
    const { result } = renderHook(() => useSubmit());
    let finish: (v: string) => void = () => undefined;
    let calls = 0;
    const write = () => {
      calls++;
      return new Promise<string>((r) => (finish = r));
    };
    let first: Promise<string | undefined> = Promise.resolve(undefined);
    let second: Promise<string | undefined> = Promise.resolve(undefined);
    act(() => {
      first = result.current.run(write);
      second = result.current.run(write);
    });
    expect(calls).toBe(1);
    expect(result.current.pending).toBe(true);
    expect(await second).toBeUndefined();
    await act(async () => {
      finish("ok");
      expect(await first).toBe("ok");
    });
    expect(result.current.pending).toBe(false);
  });

  it("keeps the error of the API and gives undefined", async () => {
    const { result } = renderHook(() => useSubmit());
    await act(async () => {
      expect(
        await result.current.run(async () => {
          throw new ApiError(409, "conflict", "Déjà là.");
        }),
      ).toBeUndefined();
    });
    expect(result.current.error?.message).toBe("Déjà là.");
    expect(result.current.pending).toBe(false);
    act(() => result.current.clearError());
    expect(result.current.error).toBeNull();
  });
});
