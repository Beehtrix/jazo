// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// emulateNativeDialog gives the <dialog> of jsdom (which has neither
// showModal nor close) the behaviour of a browser's: showModal opens it,
// close() closes it and fires « close » in a later task, as Chromium does
// for any close (Escape it could not prevent, dialog.close() from a script).
// It returns the function that removes the emulation. Not shipped: imported
// by tests only.
export function emulateNativeDialog(): () => void {
  const proto = HTMLDialogElement.prototype as unknown as Record<string, unknown>;
  const had = { showModal: proto.showModal, close: proto.close };
  proto.showModal = function (this: HTMLDialogElement) {
    if (this.open) {
      throw new DOMException("already open", "InvalidStateError");
    }
    this.setAttribute("open", "");
  };
  proto.close = function (this: HTMLDialogElement) {
    if (!this.open) {
      return;
    }
    this.removeAttribute("open");
    setTimeout(() => this.dispatchEvent(new Event("close")), 0);
  };
  return () => {
    proto.showModal = had.showModal;
    proto.close = had.close;
  };
}
