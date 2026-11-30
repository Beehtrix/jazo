// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

"use client";

import { useId, useLayoutEffect, useRef, type ReactNode } from "react";

type Props = {
  open: boolean;
  // title names the dialog; a value of the API in it goes through Truncate.
  title: ReactNode;
  // onCancel: the person closed the dialog (Escape, or a close of the
  // browser); the owner closes it (open={false}). While blockCancel (a
  // request is running), the dialog stays open instead.
  onCancel: () => void;
  blockCancel?: boolean;
  children: ReactNode;
};

function show(d: HTMLDialogElement) {
  if (typeof d.showModal === "function") {
    d.showModal();
  } else {
    d.setAttribute("open", "");
  }
}

// Modal is the one modal <dialog> of the console (ConfirmDialog renders
// through it). The element stays mounted: render it at one stable place and
// close it with open={false}, never by removing it while open. Its content
// is mounted only while the element is open, so that what it showed (the
// value of a new key) leaves the document when it closes. A close it did not
// ask for (Chromium lets a page prevent Escape once per user activation,
// then closes; dialog.close() from a script) is followed: the dialog opens
// again while a request runs (its answer must be seen in an open dialog),
// otherwise the owner is asked to close.
export function Modal({ open, title, onCancel, blockCancel = false, children }: Props) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();

  // After every render where open is true, the element is open: a layout
  // effect, so that the dialog is open before the effects of its content run
  // (a form puts the focus on its first field), and with no dependency, so
  // that a render between a close of the browser and its queued « close »
  // event (an answer landing in that task) opens it again before anything is
  // painted; the event then finds it open and does nothing.
  useLayoutEffect(() => {
    const d = ref.current;
    if (d && open && !d.open) {
      show(d);
    }
  });
  useLayoutEffect(() => {
    const d = ref.current;
    if (!d) {
      return;
    }
    if (!open && d.open) {
      if (typeof d.close === "function") {
        d.close();
      } else {
        d.removeAttribute("open");
      }
    }
  }, [open]);

  return (
    <dialog
      ref={ref}
      aria-labelledby={`${id}-title`}
      onCancel={(e) => {
        e.preventDefault();
        if (!blockCancel) {
          onCancel();
        }
      }}
      onClose={() => {
        const d = ref.current;
        // Our own close (open is false), or already open again: nothing to do.
        if (!d || !open || d.open) {
          return;
        }
        if (blockCancel) {
          show(d);
        } else {
          onCancel();
        }
      }}
      className="m-auto w-full max-w-xl rounded border border-slate-300 p-5 shadow-lg backdrop:bg-slate-900/40"
    >
      {open ? (
        <>
          <h2 id={`${id}-title`} className="text-lg font-semibold break-words">
            {title}
          </h2>
          <div className="mt-3 text-sm text-slate-800">{children}</div>
        </>
      ) : null}
    </dialog>
  );
}
