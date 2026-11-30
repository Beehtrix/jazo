// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { emulateNativeDialog } from "@/test-utils/dialog";

import { Modal } from "./Modal";

describe("Modal", () => {
  it("is a <dialog> named by its title, its content rendered only while open", () => {
    const { rerender } = render(
      <Modal open title="Déployer un modèle" onCancel={() => undefined}>
        <p>contenu</p>
      </Modal>,
    );
    const dialog = screen.getByRole("dialog", { name: "Déployer un modèle", hidden: true });
    expect(dialog.tagName).toBe("DIALOG");
    expect((dialog as HTMLDialogElement).open).toBe(true);
    expect(screen.getByText("contenu")).toBeTruthy();

    rerender(
      <Modal open={false} title="Déployer un modèle" onCancel={() => undefined}>
        <p>contenu</p>
      </Modal>,
    );
    // The same node, closed and emptied.
    expect(dialog.isConnected).toBe(true);
    expect((dialog as HTMLDialogElement).open).toBe(false);
    expect(screen.queryByText("contenu")).toBeNull();
  });

  it("asks its owner to close on Escape (cancel), unless blocked", () => {
    const onCancel = vi.fn();
    const { rerender } = render(
      <Modal open title="Clé" onCancel={onCancel} blockCancel>
        <p>contenu</p>
      </Modal>,
    );
    const dialog = screen.getByRole("dialog", { name: "Clé", hidden: true });
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(onCancel).not.toHaveBeenCalled();
    rerender(
      <Modal open title="Clé" onCancel={onCancel}>
        <p>contenu</p>
      </Modal>,
    );
    const cancel = new Event("cancel", { cancelable: true });
    fireEvent(dialog, cancel);
    expect(cancel.defaultPrevented).toBe(true);
    expect(onCancel).toHaveBeenCalledTimes(1);
  });
});

// A close the component did not ask for (a second Escape Chromium no longer
// lets it prevent, dialog.close() from a script): the content is mounted
// only while the element is open.
describe("Modal and a native close", () => {
  let restore: () => void;
  beforeEach(() => {
    restore = emulateNativeDialog();
  });
  afterEach(() => restore());

  // Owner plays a screen: « Ouvrir », a dialog whose content is « en cours »
  // while busy, then « réponse ».
  function Owner({ busy, answered }: { busy: boolean; answered: boolean }) {
    const [open, setOpen] = useState(true);
    return (
      <>
        <button type="button" onClick={() => setOpen(true)}>
          Ouvrir
        </button>
        <Modal open={open} title="Boîte" onCancel={() => setOpen(false)} blockCancel={busy}>
          <p>{answered ? "réponse" : "en cours"}</p>
        </Modal>
      </>
    );
  }

  const settle = () => act(() => new Promise((r) => setTimeout(r, 10)));

  it("(a) opens again a dialog closed while a request runs, and shows the answer in it", async () => {
    const { rerender } = render(<Owner busy answered={false} />);
    const dialog = screen.getByRole("dialog", { name: "Boîte", hidden: true }) as HTMLDialogElement;
    expect(dialog.open).toBe(true);
    dialog.close();
    await settle();
    expect(dialog.isConnected).toBe(true);
    expect(dialog.open).toBe(true);
    rerender(<Owner busy={false} answered />);
    expect(dialog.open).toBe(true);
    expect(screen.getByText("réponse")).toBeTruthy();
  });

  it("(b) asks its owner to close on a native close without a request, and its content goes", async () => {
    const onCancel = vi.fn();
    render(
      <Modal open title="Boîte" onCancel={onCancel}>
        <p>contenu</p>
      </Modal>,
    );
    const dialog = screen.getByRole("dialog", { name: "Boîte", hidden: true }) as HTMLDialogElement;
    dialog.close();
    await settle();
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it("(d) can be opened again after a native close", async () => {
    render(<Owner busy={false} answered={false} />);
    const dialog = screen.getByRole("dialog", { name: "Boîte", hidden: true }) as HTMLDialogElement;
    dialog.close();
    await settle();
    expect(dialog.open).toBe(false);
    expect(screen.queryByText("en cours")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Ouvrir" }));
    expect(dialog.open).toBe(true);
    expect(screen.getByText("en cours")).toBeTruthy();
  });

  it("does not take its own close for a native one", async () => {
    const onCancel = vi.fn();
    const { rerender } = render(
      <Modal open title="Boîte" onCancel={onCancel}>
        <p>contenu</p>
      </Modal>,
    );
    rerender(
      <Modal open={false} title="Boîte" onCancel={onCancel}>
        <p>contenu</p>
      </Modal>,
    );
    await settle();
    expect(onCancel).not.toHaveBeenCalled();
  });
});
