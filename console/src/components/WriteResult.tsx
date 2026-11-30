// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { EquivalentCommand } from "./EquivalentCommand";

// WriteResult is what a screen shows after a write that succeeded: the
// sentence saying what was done, then the « Commande équivalente » box with
// equivalent.cli of the answer, or a note when the CLI has no such command.
export function WriteResult({ message, cli, noEquivalent }: { message: string; cli: string | undefined; noEquivalent?: string }) {
  return (
    <div className="mt-4">
      <p role="status" className="rounded border border-green-300 bg-green-50 p-3 text-sm text-green-900">
        {message}
      </p>
      {cli ? <EquivalentCommand cli={cli} /> : noEquivalent ? <p className="mt-2 text-sm text-slate-700">{noEquivalent}</p> : null}
    </div>
  );
}
