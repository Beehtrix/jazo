// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useCallback, useRef, useState } from "react";

import { toApiError, type ApiError } from "@/api/errors";

// useSubmit runs one write at a time (Global Constraints of J3c: a button is
// disabled while its request runs, and a second click or Enter before the
// re-render sends nothing). run gives the answer, or undefined when the call
// failed (error then holds the ApiError to show) or another one is running.
// Nothing is ever sent again by itself.
export function useSubmit() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);
  const running = useRef(false);

  const run = useCallback(async <T>(write: () => Promise<T>): Promise<T | undefined> => {
    if (running.current) {
      return undefined;
    }
    running.current = true;
    setPending(true);
    setError(null);
    try {
      return await write();
    } catch (err) {
      setError(toApiError(err));
      return undefined;
    } finally {
      running.current = false;
      setPending(false);
    }
  }, []);

  const clearError = useCallback(() => setError(null), []);
  return { pending, error, run, clearError };
}
