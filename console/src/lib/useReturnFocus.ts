// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useCallback, useEffect, useRef, useState } from "react";

// useReturnFocus gives the focus back when a dialog closes: to the button
// that opened it (remember), or to the fallback (the heading of the screen,
// tabIndex={-1}, ref={fallbackRef}) when that button is gone (the row of a removed object).
export function useReturnFocus<F extends HTMLElement>() {
  const opener = useRef<HTMLElement | null>(null);
  const fallbackRef = useRef<F>(null);
  const [round, setRound] = useState(0);
  useEffect(() => {
    if (round > 0) {
      (opener.current?.isConnected ? opener.current : fallbackRef.current)?.focus();
    }
  }, [round]);
  const remember = useCallback((el: HTMLElement | null) => {
    opener.current = el;
  }, []);
  const restore = useCallback(() => setRound((n) => n + 1), []);
  return { fallbackRef, remember, restore };
}
