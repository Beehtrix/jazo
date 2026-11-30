// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { apiError, createFakeApi, tenant } from "@/test-utils/fakeApi";

import { TenantPicker, useTenantChoice } from "./TenantPicker";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

function Probe() {
  const choice = useTenantChoice();
  return (
    <>
      <TenantPicker choice={choice} />
      <p>choisi : {choice.selected?.name ?? "aucun"}</p>
    </>
  );
}

beforeEach(() => {
  api.reset();
});

describe("TenantPicker", () => {
  it("offers the tenants the API gives the caller, the first one chosen", async () => {
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" }), tenant({ name: "equipe-b" })] });
    render(<Probe />);
    expect(await screen.findByText("choisi : equipe-a")).toBeTruthy();
    const select = screen.getByLabelText("Locataire") as HTMLSelectElement;
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(["equipe-a", "equipe-b"]);
    await userEvent.selectOptions(select, "equipe-b");
    expect(screen.getByText("choisi : equipe-b")).toBeTruthy();
  });

  it("says when the caller has no tenant", async () => {
    api.on("GET /api/v1/tenants", { tenants: [] });
    render(<Probe />);
    expect(await screen.findByText("Aucun locataire.")).toBeTruthy();
    expect(screen.queryByLabelText("Locataire")).toBeNull();
    expect(screen.getByText("choisi : aucun")).toBeTruthy();
  });

  it("shows the error with « Réessayer »", async () => {
    api.on("GET /api/v1/tenants", apiError(503, "backend_unavailable", "Indisponible."));
    render(<Probe />);
    expect(await screen.findByText("Indisponible.")).toBeTruthy();
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" })] });
    await userEvent.click(screen.getByRole("button", { name: "Réessayer" }));
    await waitFor(() => expect(screen.getByText("choisi : equipe-a")).toBeTruthy());
  });
});
