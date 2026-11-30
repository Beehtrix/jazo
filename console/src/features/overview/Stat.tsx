// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { useId, type ReactNode } from "react";

// Stat is one figure of the overview: a region named by its label.
export function Stat({ label, children }: { label: string; children: ReactNode }) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="rounded border border-slate-200 bg-white p-4">
      <h2 id={id} className="text-sm font-medium text-slate-600">
        {label}
      </h2>
      <div className="mt-1 text-lg">{children}</div>
    </section>
  );
}
