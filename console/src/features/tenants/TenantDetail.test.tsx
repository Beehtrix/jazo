// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { admin, apiError, authOf, chefA, createFakeApi, lecteurA, tenant } from "@/test-utils/fakeApi";

import { POLL_INTERVAL_MS } from "@/lib/usePolling";
import { advance, pollingArmed } from "@/test-utils/timers";

import { NO_ALLOWED_MODELS } from "./format";
import { TenantDetail } from "./TenantDetail";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const equipeA = tenant({
  name: "equipe-a",
  displayName: "Équipe A",
  gpuQuota: "1",
  tokenQuotaPerMonth: 2_000_000,
  allowedModels: ["chat-default", "equipe-a/qwen2.5-0.5b-instruct"],
  usage: { month: "2026-11", tokens: 734_902 },
});

beforeEach(() => {
  api.reset();
  me = admin;
  api.on("GET /api/v1/tenants/equipe-a", { tenant: equipeA });
  api.on("GET /api/v1/tenants/default", { tenant: tenant({ name: "default" }) });
  api.on("GET /api/v1/tenants/chat", { tenant: tenant({ name: "chat" }) });
});

afterEach(() => {
  vi.useRealTimers();
});

describe("TenantDetail", () => {
  it("shows the tenant, its quotas and its allowed models", async () => {
    render(<TenantDetail name="equipe-a" />);
    expect(await screen.findByRole("heading", { level: 1, name: "equipe-a" })).toBeTruthy();
    expect(screen.getByText("Équipe A")).toBeTruthy();
    expect(screen.getByText("2 000 000")).toBeTruthy();
    expect(screen.getByText("equipe-a/qwen2.5-0.5b-instruct")).toBeTruthy();
    expect(screen.getByRole("region", { name: "Commande équivalente" }).textContent).toContain("jazo tenant list");
  });

  it("says that no key can be issued when the tenant allows no model", async () => {
    api.on("GET /api/v1/tenants/equipe-a", { tenant: { ...equipeA, allowedModels: [] } });
    render(<TenantDetail name="equipe-a" />);
    expect(await screen.findByText(NO_ALLOWED_MODELS)).toBeTruthy();
    expect(screen.queryByText(/aucune restriction|tous les modèles/)).toBeNull();
  });

  it.each([null, "", "A", "a/b", "../me"])("shows « Introuvable » without a call for the name %j", (name) => {
    render(<TenantDetail name={name} />);
    expect(screen.getByRole("heading", { level: 1, name: "Introuvable" })).toBeTruthy();
    expect(api.calls).toEqual([]);
  });

  it("shows « Introuvable » for a 404, without the name in the message", async () => {
    me = chefA;
    api.on("GET /api/v1/tenants/equipe-b", apiError(404, "not_found", "Ressource introuvable."));
    const { container } = render(<TenantDetail name="equipe-b" />);
    expect(await screen.findByRole("heading", { level: 1, name: "Introuvable" })).toBeTruthy();
    expect(container.textContent).not.toContain("equipe-b");
  });

  it("gives the platform administrator « Modifier » and « Supprimer »", async () => {
    render(<TenantDetail name="equipe-a" />);
    await screen.findByText("Équipe A");
    expect(screen.getByRole("button", { name: "Modifier" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Supprimer" })).toBeTruthy();
  });

  it.each(["default", "chat"])("has no « Supprimer » for %s", async (name) => {
    render(<TenantDetail name={name} />);
    await screen.findByRole("heading", { level: 1, name });
    expect(screen.getByRole("button", { name: "Modifier" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Supprimer" })).toBeNull();
  });

  it.each([
    ["chef-a", chefA],
    ["lecteur-a", lecteurA],
  ])("has no write button for %s", async (_who, m) => {
    me = m;
    render(<TenantDetail name="equipe-a" />);
    await screen.findByText("Équipe A");
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Copier"]);
  });

  it("reads the tenant again after a modification and says there is no CLI equivalent", async () => {
    let current = equipeA;
    api.on("GET /api/v1/tenants/equipe-a", () => ({ tenant: current }));
    api.on("PATCH /api/v1/tenants/equipe-a", () => {
      current = { ...equipeA, tokenQuotaPerMonth: 3_000_000 };
      return { tenant: current, equivalent: {} };
    });
    render(<TenantDetail name="equipe-a" />);
    await userEvent.click(await screen.findByRole("button", { name: "Modifier" }));
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "3000000");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(await screen.findByText("3 000 000")).toBeTruthy();
    expect(api.count("GET /api/v1/tenants/equipe-a")).toBe(2);
    expect(screen.getByText("Locataire « equipe-a » modifié.")).toBeTruthy();
    expect(screen.getByText("La CLI n'a pas de commande équivalente pour cette modification.")).toBeTruthy();
  });

  it("shows the equivalent command once the deletion is asked", async () => {
    api.on("DELETE /api/v1/tenants/equipe-a", { name: "equipe-a", equivalent: { cli: "jazo tenant delete 'equipe-a' --yes" } });
    render(<TenantDetail name="equipe-a" />);
    await userEvent.click(await screen.findByRole("button", { name: "Supprimer" }));
    await userEvent.type(screen.getByLabelText("Tapez « equipe-a » pour confirmer"), "equipe-a");
    await userEvent.click(screen.getByRole("button", { name: "Supprimer définitivement" }));
    expect(await screen.findByText("Suppression du locataire « equipe-a » demandée.")).toBeTruthy();
    const boxes = screen.getAllByRole("region", { name: "Commande équivalente" });
    expect(boxes.map((b) => b.textContent).join(" ")).toContain("jazo tenant delete 'equipe-a' --yes");
    expect(screen.getByRole("link", { name: "Retour aux locataires" }).getAttribute("href")).toBe("/locataires/");
    expect(screen.queryByRole("button", { name: "Modifier" })).toBeNull();
  });

  it("gives the focus back to « Modifier » after cancel and after a save", async () => {
    api.on("PATCH /api/v1/tenants/equipe-a", { tenant: { ...equipeA, tokenQuotaPerMonth: 1 }, equivalent: {} });
    render(<TenantDetail name="equipe-a" />);
    await userEvent.click(await screen.findByRole("button", { name: "Modifier" }));
    await userEvent.click(screen.getByRole("button", { name: "Annuler" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Modifier" }));
    await userEvent.click(screen.getByRole("button", { name: "Modifier" }));
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "1");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    await screen.findByText("Locataire « equipe-a » modifié.");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Modifier" })));
  });

  it("closes the same dialog after a deletion, keeps it mounted, and puts the focus on the heading of the result", async () => {
    api.on("DELETE /api/v1/tenants/equipe-a", { name: "equipe-a", equivalent: { cli: "jazo tenant delete 'equipe-a' --yes" } });
    const { container } = render(<TenantDetail name="equipe-a" />);
    await userEvent.click(await screen.findByRole("button", { name: "Supprimer" }));
    const dialog = container.querySelector("dialog");
    expect(dialog?.open).toBe(true);
    await userEvent.type(screen.getByLabelText("Tapez « equipe-a » pour confirmer"), "equipe-a");
    await userEvent.click(screen.getByRole("button", { name: "Supprimer définitivement" }));
    await screen.findByText("Suppression du locataire « equipe-a » demandée.");
    // The very node that was open: closed, never removed from the document.
    expect(dialog?.isConnected).toBe(true);
    expect(dialog?.open).toBe(false);
    expect(container.querySelectorAll("dialog")).toHaveLength(1);
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1, name: "equipe-a" })));
  });

  it.each([
    [404, "not_found"],
    [403, "forbidden"],
  ] as const)("stops reading a tenant being prepared once it answers %i (« Introuvable »)", async (status, code) => {
    vi.useFakeTimers();
    let n = 0;
    api.on("GET /api/v1/tenants/equipe-a", () => {
      n++;
      if (n > 1) {
        apiError(status, code, "Ressource introuvable.")();
      }
      return { tenant: { ...equipeA, ready: false } };
    });
    render(<TenantDetail name="equipe-a" />);
    await vi.waitFor(() => expect(screen.getByText("En préparation")).toBeTruthy());
    await pollingArmed();
    expect(api.count("GET /api/v1/tenants/equipe-a")).toBe(1);
    await advance(POLL_INTERVAL_MS);
    await vi.waitFor(() => expect(screen.getByRole("heading", { level: 1, name: "Introuvable" })).toBeTruthy());
    expect(api.count("GET /api/v1/tenants/equipe-a")).toBe(2);
    await advance(300_000);
    expect(api.count("GET /api/v1/tenants/equipe-a")).toBe(2);
  });

  it("stops reading the tenant after its deletion", async () => {
    vi.useFakeTimers();
    api.on("GET /api/v1/tenants/equipe-a", { tenant: { ...equipeA, ready: false } });
    api.on("DELETE /api/v1/tenants/equipe-a", { name: "equipe-a", equivalent: { cli: "jazo tenant delete 'equipe-a' --yes" } });
    render(<TenantDetail name="equipe-a" />);
    await vi.waitFor(() => expect(screen.getByRole("button", { name: "Supprimer" })).toBeTruthy());
    // The tenant is being prepared: its reading is armed before the deletion
    // (without the deletion, the next advance would read it again).
    await pollingArmed();
    // fireEvent: user-event goes through the async wrapper of Testing
    // Library, which waits on a setTimeout that the fake clock of Vitest
    // never fires.
    fireEvent.click(screen.getByRole("button", { name: "Supprimer" }));
    fireEvent.change(screen.getByLabelText("Tapez « equipe-a » pour confirmer"), { target: { value: "equipe-a" } });
    fireEvent.click(screen.getByRole("button", { name: "Supprimer définitivement" }));
    await vi.waitFor(() => expect(screen.getByText("Suppression du locataire « equipe-a » demandée.")).toBeTruthy());
    const before = api.count("GET /api/v1/tenants/equipe-a");
    await advance(300_000);
    expect(api.count("GET /api/v1/tenants/equipe-a")).toBe(before);
  });
});
