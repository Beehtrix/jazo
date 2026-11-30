// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useState } from "react";

// KeyValueOnce shows the value of a key just issued, with its warning and
// « Copier la valeur » (Clipboard API). It is rendered by the creation dialog
// only, from that dialog's own state: the value is in no context, cache,
// address, storage, log or error message, and leaves the document with the
// dialog's content.
export function KeyValueOnce({ value }: { value: string }) {
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied("ok");
    } catch {
      // The cause is not shown: it could repeat the value.
      setCopied("failed");
    }
  };
  return (
    <section aria-label="Valeur de la clé" className="mt-2 rounded border border-amber-300 bg-amber-50 p-3">
      <p className="font-medium text-amber-900">
        Cette valeur ne sera plus affichée. Copiez-la maintenant et gardez-la en lieu sûr : en cas de perte, révoquez la clé et créez-en une autre.
      </p>
      <pre className="mt-2 overflow-x-auto rounded bg-white p-2 font-mono text-sm break-all whitespace-pre-wrap select-all">
        <code>{value}</code>
      </pre>
      <div className="mt-2 flex items-center gap-3">
        <button type="button" onClick={copy} className="rounded border border-slate-300 bg-white px-2 py-1 text-sm hover:bg-slate-50">
          Copier la valeur
        </button>
        <p role="status" className="text-xs text-slate-700">
          {copied === "ok" ? "Valeur copiée." : copied === "failed" ? "Copie impossible : sélectionnez la valeur et copiez-la." : ""}
        </p>
      </div>
    </section>
  );
}
