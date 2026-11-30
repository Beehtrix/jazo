// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { emulateNativeDialog } from "@/test-utils/dialog";
import { documentHolds } from "@/test-utils/dom";
import { apiError, createFakeApi } from "@/test-utils/fakeApi";

import { CreateKeyDialog, type KeyIssued } from "./CreateKeyDialog";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

const CANARY = "sk-canary-7f3a9c1e5b2d4086";
const issued = { name: "ci", value: CANARY, equivalent: { cli: "jazo key create 'ci' --tenant 'equipe-a'" } };
const NOT_ISSUED = "La clé a été créée, mais sa valeur n'a pas pu être remise dans le délai imparti ; supprimez-la puis créez-la de nouveau.";

// Harness plays the screen: it opens the dialog and closes it when asked.
function Harness({ onIssued, onNotIssued }: { onIssued: (r: KeyIssued) => void; onNotIssued: (name: string) => void }) {
  const [open, setOpen] = useState(true);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Ouvrir
      </button>
      <CreateKeyDialog tenant="equipe-a" open={open} onClose={() => setOpen(false)} onIssued={onIssued} onNotIssued={onNotIssued} />
    </>
  );
}

function setup() {
  const onIssued = vi.fn();
  const onNotIssued = vi.fn();
  render(<Harness onIssued={onIssued} onNotIssued={onNotIssued} />);
  return { onIssued, onNotIssued };
}

const nameField = () => screen.getByLabelText("Nom de la clé");
const create = () => screen.getByRole("button", { name: "Créer la clé", hidden: true });

beforeEach(() => {
  api.reset();
  Object.defineProperty(navigator, "clipboard", { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
});

describe("CreateKeyDialog", () => {
  it("is a <dialog> for the tenant, its name field focused", () => {
    setup();
    const dialog = screen.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »", hidden: true });
    expect(dialog.tagName).toBe("DIALOG");
    expect(document.activeElement).toBe(nameField());
  });

  it("refuses a name the API would refuse, without any call", async () => {
    setup();
    await userEvent.type(nameField(), "app-apikey");
    await userEvent.click(create());
    expect(screen.getByText("Le nom de la clé ne peut pas se terminer par « -apikey » : ce suffixe est réservé.")).toBeTruthy();
    expect(nameField().getAttribute("aria-invalid")).toBe("true");
    expect(api.calls).toHaveLength(0);
  });

  it("shows the value once in the dialog, gives the screen everything but the value, and forgets it on close", async () => {
    api.on("POST /api/v1/tenants/equipe-a/keys", issued);
    const { onIssued } = setup();
    await userEvent.type(nameField(), "ci");
    await userEvent.click(create());
    const dialog = await screen.findByRole("dialog", { name: "Clé « ci » créée" });
    expect(dialog.querySelector("code")?.textContent).toBe(CANARY);
    expect(screen.getByText("Cette valeur ne sera plus affichée.", { exact: false })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Copier la valeur" })).toBeTruthy();
    expect(api.calls[0]?.body).toEqual({ name: "ci" });
    expect(onIssued).toHaveBeenCalledWith({ name: "ci", equivalent: issued.equivalent });
    expect(JSON.stringify(onIssued.mock.calls)).not.toContain(CANARY);
    // The helper finds the value while it is shown...
    expect(documentHolds(CANARY)).toBe(true);

    await userEvent.click(screen.getByRole("button", { name: "Fermer" }));
    expect((dialog as HTMLDialogElement).open).toBe(false);
    expect(dialog.isConnected).toBe(true);
    // ...and nowhere once the dialog is closed.
    expect(documentHolds(CANARY)).toBe(false);

    // Opened again: an empty form, not the value of before.
    await userEvent.click(screen.getByRole("button", { name: "Ouvrir" }));
    expect((nameField() as HTMLInputElement).value).toBe("");
    expect(documentHolds(CANARY)).toBe(false);
  });

  it("forgets the value when closed with Escape", async () => {
    api.on("POST /api/v1/tenants/equipe-a/keys", issued);
    setup();
    await userEvent.type(nameField(), "ci");
    await userEvent.click(create());
    const dialog = await screen.findByRole("dialog", { name: "Clé « ci » créée" });
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    await waitFor(() => expect((dialog as HTMLDialogElement).open).toBe(false));
    expect(documentHolds(CANARY)).toBe(false);
  });

  it("on 504 key_not_issued, shows the message of the API, no value, and tells the screen the key exists", async () => {
    api.on("POST /api/v1/tenants/equipe-a/keys", apiError(504, "key_not_issued", NOT_ISSUED));
    const { onIssued, onNotIssued } = setup();
    await userEvent.type(nameField(), "ci");
    await userEvent.click(create());
    expect(await screen.findByText(NOT_ISSUED)).toBeTruthy();
    expect(onNotIssued).toHaveBeenCalledWith("ci");
    expect(onIssued).not.toHaveBeenCalled();
    expect(screen.queryByRole("region", { name: "Valeur de la clé" })).toBeNull();
  });

  it("sends one POST on a double click, the button disabled meanwhile", async () => {
    let release: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/tenants/equipe-a/keys", () => new Promise((r) => (release = r)));
    setup();
    await userEvent.type(nameField(), "ci");
    await userEvent.dblClick(create());
    await userEvent.type(nameField(), "{Enter}");
    expect(api.count("POST /api/v1/tenants/equipe-a/keys")).toBe(1);
    expect((create() as HTMLButtonElement).disabled).toBe(true);
    release(issued);
    expect(await screen.findByRole("dialog", { name: "Clé « ci » créée" })).toBeTruthy();
    expect(api.count("POST /api/v1/tenants/equipe-a/keys")).toBe(1);
  });

  it("shows a refusal of the API (name taken) and keeps the form", async () => {
    api.on("POST /api/v1/tenants/equipe-a/keys", apiError(409, "conflict", "Une clé de ce nom existe déjà."));
    setup();
    await userEvent.type(nameField(), "app-web");
    await userEvent.click(create());
    expect(await screen.findByText("Une clé de ce nom existe déjà.")).toBeTruthy();
    expect((nameField() as HTMLInputElement).value).toBe("app-web");
  });
});

describe("CreateKeyDialog and a native close", () => {
  let restore: () => void;
  beforeEach(() => {
    restore = emulateNativeDialog();
  });
  afterEach(() => restore());

  it("never holds the value in a closed dialog when the answer lands before the queued close event", async () => {
    let release: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/tenants/equipe-a/keys", () => new Promise((r) => (release = r)));
    const onClose = vi.fn();
    function Owner() {
      const [open, setOpen] = useState(true);
      return (
        <CreateKeyDialog
          tenant="equipe-a"
          open={open}
          onClose={() => {
            onClose();
            setOpen(false);
          }}
          onIssued={() => undefined}
          onNotIssued={() => undefined}
        />
      );
    }
    render(<Owner />);
    const dialog = screen.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »", hidden: true }) as HTMLDialogElement;
    await userEvent.type(nameField(), "ci");
    await userEvent.click(create());
    // The browser closes the dialog, its « close » event queued for a later
    // task; the answer lands (microtasks) before that task.
    await act(async () => {
      dialog.close();
      release(issued);
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }
    });
    expect(documentHolds(CANARY) && !dialog.open).toBe(false);
    expect(documentHolds(CANARY)).toBe(true);
    // The queued close event, then a while.
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(onClose).not.toHaveBeenCalled();
    expect(dialog.open).toBe(true);
    expect(dialog.querySelector("code")?.textContent).toBe(CANARY);
    await userEvent.click(screen.getByRole("button", { name: "Fermer" }));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(dialog.open).toBe(false);
    expect(documentHolds(CANARY)).toBe(false);
  });

  it("(c) never holds the value in a closed dialog: closed natively during the POST, it opens again and shows the value", async () => {
    let release: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/tenants/equipe-a/keys", () => new Promise((r) => (release = r)));
    setup();
    const dialog = screen.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »", hidden: true }) as HTMLDialogElement;
    await userEvent.type(nameField(), "ci");
    await userEvent.click(create());
    dialog.close();
    await act(() => new Promise((r) => setTimeout(r, 10)));
    expect(dialog.open || !documentHolds(CANARY)).toBe(true);
    await act(async () => {
      release(issued);
      await new Promise((r) => setTimeout(r, 10));
    });
    // Each step: the value is in the document only inside an open dialog.
    expect(documentHolds(CANARY)).toBe(true);
    expect(dialog.open).toBe(true);
    expect(dialog.querySelector("code")?.textContent).toBe(CANARY);
    await userEvent.click(screen.getByRole("button", { name: "Fermer" }));
    await act(() => new Promise((r) => setTimeout(r, 10)));
    expect(dialog.open).toBe(false);
    expect(documentHolds(CANARY)).toBe(false);
    // Not stuck: it opens again, empty.
    await userEvent.click(screen.getByRole("button", { name: "Ouvrir" }));
    expect(dialog.open).toBe(true);
    expect((nameField() as HTMLInputElement).value).toBe("");
  });
});
