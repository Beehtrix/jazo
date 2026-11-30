// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useEffect, useRef, useState } from "react";

import type { ApiError } from "@/api/errors";

// POLL_INTERVAL_MS: how long after an answer a screen reads again what is not
// final yet (a tenant being prepared, a model starting); after a failed
// re-read the delay doubles, up to POLL_MAX_INTERVAL_MS, and comes back to
// POLL_INTERVAL_MS after a success.
export const POLL_INTERVAL_MS = 5_000;
export const POLL_MAX_INTERVAL_MS = 60_000;

// Polled is what usePolling needs of a read (the result of useApi).
export type Polled = { loading: boolean; error?: ApiError; reload(): void };

function visibleNow(): boolean {
  return document.visibilityState === "visible";
}

// usePolling reads read again while active: a timer armed once each answer
// has settled (never two reads at once, never an abort of a read in flight),
// paused while the tab is hidden (one read at once when it shows again), and
// stopped on unmount and once the session is lost or the person signed out
// (unauthenticated).
export function usePolling(active: boolean, read: Polled): void {
  const { loading, error, reload } = read;
  const latest = useRef(reload);
  useEffect(() => {
    latest.current = reload;
  });
  const [visible, setVisible] = useState(visibleNow);
  const delay = useRef(POLL_INTERVAL_MS);
  const wasLoading = useRef(loading);

  useEffect(() => {
    const onVisibility = () => setVisible(visibleNow());
    document.addEventListener("visibilitychange", onVisibility);
    return () => document.removeEventListener("visibilitychange", onVisibility);
  }, []);

  const stopped = !active || loading || error?.code === "unauthenticated";
  const stoppedNow = useRef(stopped);

  // Each settled answer sets the next delay: doubled after an error, back to
  // POLL_INTERVAL_MS after a success. (Declared before the timer: effects
  // run in order.)
  useEffect(() => {
    if (wasLoading.current && !loading) {
      delay.current = error ? Math.min(delay.current * 2, POLL_MAX_INTERVAL_MS) : POLL_INTERVAL_MS;
    }
    wasLoading.current = loading;
    stoppedNow.current = stopped;
  }, [loading, error, stopped]);

  // The tab showing again reads at once (the timer was dropped while hidden).
  const hiddenOnce = useRef(false);
  useEffect(() => {
    if (!visible) {
      hiddenOnce.current = true;
      return;
    }
    if (hiddenOnce.current) {
      hiddenOnce.current = false;
      if (!stoppedNow.current) {
        latest.current();
      }
    }
  }, [visible]);

  useEffect(() => {
    if (stopped || !visible) {
      return;
    }
    const id = setTimeout(() => latest.current(), delay.current);
    return () => clearTimeout(id);
  }, [stopped, visible, loading]);
}
