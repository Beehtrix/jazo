// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useApi } from "@/api/hooks";
import { apiError, createFakeApi } from "@/test-utils/fakeApi";

import { POLL_INTERVAL_MS, POLL_MAX_INTERVAL_MS, usePolling } from "./usePolling";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

let visibility: DocumentVisibilityState = "visible";
function setVisibility(v: DocumentVisibilityState) {
  visibility = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

// times: when (fake clock, from the start) each read of /api/v1/x began.
let times: number[] = [];
let start = 0;
// answer gives the answer of the n-th read (from 0).
let answer: (n: number) => unknown = () => ({ v: 0 });

function Probe({ active = true }: { active?: boolean }) {
  const r = useApi<{ v: number }>("/api/v1/x");
  usePolling(active, r);
  return (
    <p data-testid="probe">
      {r.data ? `v=${r.data.v}` : "vide"}
      {r.error ? " erreur" : ""}
    </p>
  );
}

const probe = () => screen.getByTestId("probe").textContent;

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

beforeEach(() => {
  vi.useFakeTimers();
  start = Date.now();
  times = [];
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  api.reset();
  answer = (n) => ({ v: n });
  api.on("GET /api/v1/x", () => {
    const n = times.length;
    times.push(Date.now() - start);
    return answer(n);
  });
});

afterEach(() => {
  vi.useRealTimers();
});

describe("usePolling", () => {
  it("reads again 5 s after each answer while active and the tab is visible", async () => {
    expect(POLL_INTERVAL_MS).toBe(5_000);
    render(<Probe />);
    await advance(0);
    expect(times).toEqual([0]);
    await advance(4_999);
    expect(times).toEqual([0]);
    await advance(1);
    expect(times).toEqual([0, 5_000]);
    await advance(5_000);
    expect(times).toEqual([0, 5_000, 10_000]);
    expect(probe()).toBe("v=2");
  });

  it("never reads again when inactive", async () => {
    render(<Probe active={false} />);
    await advance(60_000);
    expect(times).toEqual([0]);
  });

  it("delivers a re-read that takes 7 s: no overlap, no abort", async () => {
    answer = (n) => (n === 1 ? new Promise((r) => setTimeout(() => r({ v: 1 }), 7_000)) : { v: n });
    render(<Probe />);
    await advance(0); // the first read settles
    await advance(5_000);
    expect(times).toEqual([0, 5_000]);
    await advance(6_999);
    expect(times).toEqual([0, 5_000]);
    expect(probe()).toBe("v=0");
    await advance(1);
    expect(probe()).toBe("v=1");
    await advance(5_000);
    expect(times).toEqual([0, 5_000, 17_000]);
  });

  it("keeps the last good data with the error, and backs off 10, 20, 40, 60, 60 s, then 5 s after a success", async () => {
    let failing = true;
    answer = (n) => (n === 0 || !failing ? { v: n } : apiError(503, "backend_unavailable", "Indisponible.")());
    render(<Probe />);
    await advance(0); // the first read settles
    await advance(5_000);
    expect(probe()).toBe("v=0 erreur");
    for (const total of [15_000, 35_000, 75_000, 135_000, 195_000]) {
      await advance(total - (Date.now() - start));
    }
    expect(times).toEqual([0, 5_000, 15_000, 35_000, 75_000, 135_000, 195_000]);
    expect(POLL_MAX_INTERVAL_MS).toBe(60_000);
    expect(probe()).toBe("v=0 erreur");
    failing = false;
    await advance(60_000);
    expect(probe()).toBe("v=7");
    await advance(5_000);
    expect(times.slice(-3)).toEqual([195_000, 255_000, 260_000]);
  });

  it("pauses in a hidden tab and reads at once when it shows again", async () => {
    render(<Probe />);
    await advance(0);
    act(() => setVisibility("hidden"));
    await advance(60_000);
    expect(times).toEqual([0]);
    act(() => setVisibility("visible"));
    await advance(0);
    expect(times).toEqual([0, 60_000]);
    await advance(5_000);
    expect(times).toEqual([0, 60_000, 65_000]);
  });

  it("does not start in a hidden tab", async () => {
    visibility = "hidden";
    render(<Probe />);
    await advance(60_000);
    expect(times).toEqual([0]);
  });

  it("stops when unmounted", async () => {
    const { unmount } = render(<Probe />);
    await advance(0);
    unmount();
    await advance(60_000);
    expect(times).toEqual([0]);
  });

  it("stops once the session is lost or the person signed out (unauthenticated)", async () => {
    answer = (n) => (n === 0 ? { v: 0 } : apiError(401, "unauthenticated", "Votre session a pris fin : reconnexion en cours.")());
    render(<Probe />);
    await advance(0); // the first read settles
    await advance(5_000);
    expect(times).toEqual([0, 5_000]);
    await advance(300_000);
    expect(times).toEqual([0, 5_000]);
  });
});
