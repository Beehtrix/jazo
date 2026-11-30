// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { apiError, createFakeApi } from "@/test-utils/fakeApi";

import { DeleteTenantDialog } from "./DeleteTenantDialog";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

beforeEach(() => {
  api.reset();
});

function confirmButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: "Supprimer définitivement" }) as HTMLButtonElement;
}

describe("DeleteTenantDialog", () => {
  it("enables the button only once the exact name is typed again", async () => {
    render(<DeleteTenantDialog name="equipe-c" open onClose={vi.fn()} onDeleted={vi.fn()} />);
    const input = screen.getByLabelText("Tapez « equipe-c » pour confirmer");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.type(input, "equipe-");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.type(input, "C");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.clear(input);
    await userEvent.type(input, "equipe-c ");
    expect(confirmButton().disabled).toBe(true);
    await userEvent.clear(input);
    await userEvent.type(input, "equipe-c");
    expect(confirmButton().disabled).toBe(false);
    expect(api.calls).toEqual([]);
  });

  it("deletes with the confirmation in the body and gives the answer", async () => {
    const answer = { name: "equipe-c", equivalent: { cli: "jazo tenant delete 'equipe-c' --yes" } };
    api.on("DELETE /api/v1/tenants/equipe-c", answer);
    const onDeleted = vi.fn();
    render(<DeleteTenantDialog name="equipe-c" open onClose={vi.fn()} onDeleted={onDeleted} />);
    await userEvent.type(screen.getByLabelText("Tapez « equipe-c » pour confirmer"), "equipe-c");
    await userEvent.click(confirmButton());
    await waitFor(() => expect(onDeleted).toHaveBeenCalledWith(answer));
    expect(api.calls).toEqual([{ method: "DELETE", path: "/api/v1/tenants/equipe-c", body: { confirm: "equipe-c" } }]);
  });

  it("stays open with the message of a 409", async () => {
    api.on("DELETE /api/v1/tenants/equipe-c", apiError(409, "conflict", "Ce locataire est géré par la plateforme (Flux) : il ne peut pas être supprimé par l'API."));
    const onDeleted = vi.fn();
    render(<DeleteTenantDialog name="equipe-c" open onClose={vi.fn()} onDeleted={onDeleted} />);
    await userEvent.type(screen.getByLabelText("Tapez « equipe-c » pour confirmer"), "equipe-c");
    await userEvent.click(confirmButton());
    expect((await screen.findByRole("alert")).textContent).toContain("il ne peut pas être supprimé par l'API.");
    expect(onDeleted).not.toHaveBeenCalled();
    expect(screen.getByRole("heading", { name: "Supprimer le locataire « equipe-c »" })).toBeTruthy();
  });
});
