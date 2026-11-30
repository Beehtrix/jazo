// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useCallback, useEffect, useState } from "react";

import { apiFetch } from "./client";
import { toApiError, type ApiError } from "./errors";

// passing: a failure that says nothing of the caller's rights nor of the
// data (the API unreachable, a 5xx): the last good data of the same path is
// kept, shown with the error. A 401, 403 or 404 drops it: the caller may no
// longer read it, or it no longer exists.
function passing(e: ApiError): boolean {
  return e.status === 0 || e.status >= 500;
}

type Result<T> = { key: string; path: string; data?: T; error?: ApiError };

// useApi reads path (a GET of /api/v1; null: nothing to read yet). While a
// reload runs, and when it fails for a passing reason (passing), the data of
// the last good answer for the same path stays.
export function useApi<T>(path: string | null): { data?: T; error?: ApiError; loading: boolean; reload(): void } {
  const [round, setRound] = useState(0);
  const [result, setResult] = useState<Result<T> | null>(null);
  const key = `${round}\u0000${path ?? ""}`;

  useEffect(() => {
    if (path === null) {
      return;
    }
    const ctl = new AbortController();
    apiFetch<T>(path, { signal: ctl.signal }).then(
      (data) => {
        if (!ctl.signal.aborted) {
          setResult({ key, path, data });
        }
      },
      (err: unknown) => {
        if (!ctl.signal.aborted) {
          const e = toApiError(err);
          setResult((prev) => ({ key, path, data: prev?.path === path && passing(e) ? prev.data : undefined, error: e }));
        }
      },
    );
    return () => ctl.abort();
  }, [key, path]);

  const reload = useCallback(() => setRound((r) => r + 1), []);
  if (path === null) {
    return { loading: false, reload };
  }
  if (result?.key === key) {
    return { data: result.data, error: result.error, loading: false, reload };
  }
  return { data: result?.path === path ? result.data : undefined, loading: true, reload };
}
