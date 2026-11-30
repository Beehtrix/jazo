// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useEffect, useRef } from "react";

// useRefresh calls reload each time round changes after the first render
// (the « Actualiser » button of the screen increments it).
export function useRefresh(round: number, ...reloads: (() => void)[]): void {
  const seen = useRef(round);
  const latest = useRef(reloads);
  useEffect(() => {
    latest.current = reloads;
  });
  useEffect(() => {
    if (round !== seen.current) {
      seen.current = round;
      for (const r of latest.current) {
        r();
      }
    }
  }, [round]);
}
