// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useId, type ReactNode } from "react";

export type ControlProps = { id: string; "aria-describedby"?: string; "aria-invalid"?: boolean };

// Field gives a control its label, its hint, its error and its warning (a
// remark that does not block the submit), tied by id; the control itself is
// rendered by children (input, select, textarea).
export function Field({
  label,
  hint,
  error,
  warning,
  children,
}: {
  label: string;
  hint?: string;
  error?: string | null;
  warning?: string | null;
  children: (p: ControlProps) => ReactNode;
}) {
  const id = useId();
  const hintId = `${id}-hint`;
  const errorId = `${id}-error`;
  const warningId = `${id}-warning`;
  const described = [hint ? hintId : "", error ? errorId : "", warning ? warningId : ""].filter(Boolean).join(" ");
  return (
    <div className="mb-3">
      <label htmlFor={id} className="block text-sm font-medium text-slate-800">
        {label}
      </label>
      {children({ id, "aria-describedby": described || undefined, "aria-invalid": error ? true : undefined })}
      {hint ? (
        <p id={hintId} className="mt-1 text-xs text-slate-600">
          {hint}
        </p>
      ) : null}
      {error ? (
        <p id={errorId} className="mt-1 text-xs text-red-800">
          {error}
        </p>
      ) : null}
      {warning ? (
        <p id={warningId} className="mt-1 text-xs text-amber-900">
          {warning}
        </p>
      ) : null}
    </div>
  );
}
