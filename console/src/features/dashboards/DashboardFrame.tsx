// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useRef, useState, type KeyboardEvent } from "react";

import { frameUrl, grafanaPageUrl, views } from "./views";

// DashboardFrame shows the six views as tabs, the chosen one in a frame
// served by Grafana on its own host (D38: another origin of the same site, so
// that no script of Grafana reads the memory of the console, and its cookie
// is first-party). The sign-in is automatic while the Keycloak session lives
// (auto_login, redirects only); when the frame stays empty or refused, the
// link « Ouvrir dans Grafana » opens the view in a tab of its own. The
// console does not try to tell a refused frame from a loaded one.
export function DashboardFrame({ grafanaUrl }: { grafanaUrl: string }) {
  const [current, setCurrent] = useState(0);
  const tabs = useRef<(HTMLButtonElement | null)[]>([]);
  const view = views[current] ?? views[0]!;

  const choose = (i: number) => {
    const n = (i + views.length) % views.length;
    setCurrent(n);
    tabs.current[n]?.focus();
  };
  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    const moves: Record<string, number> = { ArrowRight: current + 1, ArrowLeft: current - 1, Home: 0, End: views.length - 1 };
    const to = moves[e.key];
    if (to !== undefined) {
      e.preventDefault();
      choose(to);
    }
  };

  return (
    <>
      <div role="tablist" aria-label="Vues Grafana" className="mt-4 flex flex-wrap gap-1 border-b border-slate-200">
        {views.map((v, i) => {
          const selected = i === current;
          return (
            <button
              key={v.uid}
              ref={(el) => {
                tabs.current[i] = el;
              }}
              type="button"
              role="tab"
              id={`tab-${v.uid}`}
              aria-selected={selected}
              aria-controls={`panel-${v.uid}`}
              tabIndex={selected ? 0 : -1}
              onClick={() => choose(i)}
              onKeyDown={onKeyDown}
              className={`-mb-px rounded-t border px-3 py-2 text-sm ${selected ? "border-slate-200 border-b-white bg-white font-medium text-blue-800" : "border-transparent text-slate-700 hover:bg-slate-100"}`}
            >
              {v.title}
            </button>
          );
        })}
      </div>
      <div role="tabpanel" id={`panel-${view.uid}`} aria-labelledby={`tab-${view.uid}`} className="mt-3">
        <p className="mb-2 text-sm text-slate-700">
          La vue ne s&apos;affiche pas ? Votre session Grafana a peut-être pris fin :{" "}
          <a href={grafanaPageUrl(grafanaUrl, view.uid)} target="_blank" rel="noopener noreferrer" className="text-blue-700 underline">
            Ouvrir dans Grafana
          </a>
          .
        </p>
        <iframe
          key={view.uid}
          title={`Vue Grafana : ${view.title}`}
          src={frameUrl(grafanaUrl, view.uid)}
          referrerPolicy="no-referrer"
          className="h-[70vh] min-h-[480px] w-full rounded border border-slate-200 bg-white"
        />
      </div>
    </>
  );
}
