// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { ConfirmDialog } from "./ConfirmDialog";

describe("ConfirmDialog", () => {
  it("asks to type the name again before confirming, and confirms once", async () => {
    let resolve: () => void = () => undefined;
    const onConfirm = vi.fn(() => new Promise<void>((r) => (resolve = r)));
    render(
      <ConfirmDialog open title="Supprimer equipe-c" body="Ses clés et ses modèles seront supprimés." confirmLabel="Supprimer" requireText="equipe-c" onConfirm={onConfirm} onClose={() => undefined} />,
    );
    const confirm = screen.getByRole("button", { name: "Supprimer", hidden: true });
    expect((confirm as HTMLButtonElement).disabled).toBe(true);
    await userEvent.type(screen.getByLabelText("Tapez « equipe-c » pour confirmer"), "equipe-c");
    expect((confirm as HTMLButtonElement).disabled).toBe(false);
    await userEvent.dblClick(confirm);
    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect((confirm as HTMLButtonElement).disabled).toBe(true);
    resolve();
  });

  it("closes on Annuler", async () => {
    const onClose = vi.fn();
    render(<ConfirmDialog open title="Révoquer" body="La clé cessera de fonctionner." confirmLabel="Révoquer" onConfirm={() => undefined} onClose={onClose} />);
    expect(screen.getByRole("dialog", { name: "Révoquer", hidden: true }).tagName).toBe("DIALOG");
    await userEvent.click(screen.getByRole("button", { name: "Annuler", hidden: true }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
