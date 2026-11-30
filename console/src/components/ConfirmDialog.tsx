// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useId, useRef, useState, type ReactNode } from "react";

import { Modal } from "./Modal";

type Props = {
  open: boolean;
  title: ReactNode;
  body: ReactNode;
  confirmLabel: string;
  // requireText must be typed again to confirm (the name of what is deleted).
  requireText?: string;
  // onConfirm runs once per click; the button stays disabled until it ends.
  onConfirm: () => Promise<void> | void;
  onClose: () => void;
};

// ConfirmDialog asks to confirm an action, in a Modal: closing is refused
// while the action runs.
export function ConfirmDialog({ open, title, body, confirmLabel, requireText, onConfirm, onClose }: Props) {
  const id = useId();
  const [typed, setTyped] = useState("");
  const [pending, setPending] = useState(false);
  // A second click before the re-render must not run onConfirm again.
  const running = useRef(false);

  const close = () => {
    setTyped("");
    onClose();
  };
  const blocked = pending || (requireText !== undefined && typed !== requireText);
  const confirm = async () => {
    if (blocked || running.current) {
      return;
    }
    running.current = true;
    setPending(true);
    try {
      await onConfirm();
    } catch {
      // The caller shows its error in body.
    } finally {
      running.current = false;
      setPending(false);
    }
  };
  return (
    <Modal open={open} title={title} onCancel={close} blockCancel={pending}>
      <div>{body}</div>
      {requireText !== undefined ? (
        <div className="mt-3">
          <label htmlFor={`${id}-text`} className="block text-sm">
            Tapez « {requireText} » pour confirmer
          </label>
          <input
            id={`${id}-text`}
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            autoComplete="off"
            className="mt-1 w-full rounded border border-slate-300 px-2 py-1"
          />
        </div>
      ) : null}
      <div className="mt-5 flex justify-end gap-2">
        <button type="button" onClick={close} disabled={pending} className="rounded border border-slate-300 px-3 py-1">
          Annuler
        </button>
        <button type="button" onClick={confirm} disabled={blocked} className="rounded bg-red-700 px-3 py-1 text-white disabled:opacity-50">
          {confirmLabel}
        </button>
      </div>
    </Modal>
  );
}
