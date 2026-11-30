// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Steady polling tests (fake timers, no real time): wait until the screen
// has armed its polling timer, then move the fake clock with the async form,
// so that timers and promise callbacks interleave under act. Not shipped:
// imported by tests only.
import { act } from "@testing-library/react";
import { expect, vi } from "vitest";

// pollingArmed waits until at least one timer is pending (usePolling arms
// one after each settled answer, in a passive effect).
export async function pollingArmed(): Promise<void> {
  await vi.waitFor(() => expect(vi.getTimerCount()).toBeGreaterThan(0));
}

export async function advance(ms: number): Promise<void> {
  await act(() => vi.advanceTimersByTimeAsync(ms));
}
