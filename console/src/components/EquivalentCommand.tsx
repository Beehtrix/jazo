// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState } from "react";

import hints from "@/cli-hints.json";

import { printable } from "./Truncate";

export type CliHintKey = keyof typeof hints;

// shq quotes a value for a POSIX shell, as the equivalents of jazo-api do.
export function shq(s: string): string {
  return `'${s.replaceAll("'", `'\\''`)}'`;
}

// cliHint is the read command of a screen (console/src/cli-hints.json), its
// {tenant} replaced by the quoted tenant.
export function cliHint(key: CliHintKey, vars: { tenant?: string } = {}): string {
  const line: string = hints[key];
  return vars.tenant === undefined ? line : line.replaceAll("{tenant}", shq(vars.tenant));
}

// EquivalentCommand shows the jazo command that does the same (equivalent.cli
// of a write, or a hint of cli-hints.json), copiable; nothing without one.
export function EquivalentCommand({ cli }: { cli: string | undefined }) {
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");
  if (!cli) {
    return null;
  }
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(cli);
      setCopied("ok");
    } catch {
      setCopied("failed");
    }
  };
  return (
    <section aria-label="Commande équivalente" className="mt-4 rounded border border-slate-200 bg-slate-100 p-3">
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-sm font-medium text-slate-700">Commande équivalente</h2>
        <button type="button" onClick={copy} className="rounded border border-slate-300 bg-white px-2 py-1 text-sm hover:bg-slate-50">
          Copier
        </button>
      </div>
      <pre className="mt-2 overflow-x-auto font-mono text-sm whitespace-pre-wrap break-all">
        {/* Shown as every value of the API (Truncate): control characters
            made visible, the text isolated for bidirectional rendering. The
            copy keeps the command itself. */}
        <code>
          <bdi>{printable(cli)}</bdi>
        </code>
      </pre>
      <p role="status" className="mt-1 text-xs text-slate-600">
        {copied === "ok" ? "Commande copiée." : copied === "failed" ? "Copie impossible : sélectionnez le texte." : ""}
      </p>
    </section>
  );
}
