// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { ApiError } from "@/api/errors";
import { admin, apiError, authOf, chefA, createFakeApi, lecteurA, tenant } from "@/test-utils/fakeApi";

import { POLL_INTERVAL_MS } from "@/lib/usePolling";
import { advance, pollingArmed } from "@/test-utils/timers";

import { NO_ALLOWED_MODELS } from "./format";
import { TenantList } from "./TenantList";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const seed = [
  tenant({ name: "default", displayName: "Locataire par défaut", usage: { month: "2026-11", tokens: 182_340 } }),
  tenant({ name: "equipe-a", displayName: "Équipe A", tokenQuotaPerMonth: 2_000_000, usage: { month: "2026-11", tokens: 734_902 } }),
];

beforeEach(() => {
  api.reset();
  me = admin;
  api.on("GET /api/v1/tenants", () => ({ tenants: seed }));
});

afterEach(() => {
  vi.useRealTimers();
});

function table() {
  return screen.getByRole("table", { name: "Locataires" });
}

describe("TenantList", () => {
  it("lists the tenants with a link to each, and the read command", async () => {
    render(<TenantList />);
    await waitFor(() => expect(within(table()).getByText("Équipe A")).toBeTruthy());
    const link = within(table()).getByRole("link", { name: "equipe-a" });
    expect(link.getAttribute("href")).toBe("/locataires/detail/?nom=equipe-a");
    expect(within(table()).getByText("2 000 000")).toBeTruthy();
    expect(within(table()).getAllByText("sans quota")).toHaveLength(1);
    expect(screen.getByRole("region", { name: "Commande équivalente" }).textContent).toContain("jazo tenant list");
  });

  it("offers the creation to the platform administrator only", async () => {
    render(<TenantList />);
    await screen.findByText("Équipe A");
    expect(screen.getByRole("button", { name: "Créer un locataire" })).toBeTruthy();
  });

  it.each([
    ["chef-a", chefA],
    ["lecteur-a", lecteurA],
  ])("shows no write button to %s", async (_who, m) => {
    me = m;
    api.on("GET /api/v1/tenants", { tenants: [seed[1]] });
    render(<TenantList />);
    await screen.findByText("Équipe A");
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Copier"]);
  });

  it("reads the list again after a creation and shows the equivalent command", async () => {
    let tenants = seed;
    api.on("GET /api/v1/tenants", () => ({ tenants }));
    api.on("POST /api/v1/tenants", () => {
      tenants = [...seed, tenant({ name: "equipe-c" })];
      return { tenant: tenant({ name: "equipe-c" }), equivalent: { cli: "jazo tenant create 'equipe-c' --token-quota 1000" } };
    });
    render(<TenantList />);
    await screen.findByText("Équipe A");
    await userEvent.click(screen.getByRole("button", { name: "Créer un locataire" }));
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    await waitFor(() => expect(within(table()).getByRole("link", { name: "equipe-c" })).toBeTruthy());
    expect(api.count("GET /api/v1/tenants")).toBe(2);
    const boxes = screen.getAllByRole("region", { name: "Commande équivalente" });
    expect(boxes.map((b) => b.textContent).join(" ")).toContain("jazo tenant create 'equipe-c' --token-quota 1000");
    expect(screen.getByText("Locataire « equipe-c » créé.")).toBeTruthy();
    expect(screen.queryByText(NO_ALLOWED_MODELS, { exact: false })).toBeNull();
    expect(screen.queryByLabelText("Nom")).toBeNull();
  });

  it("repeats after a creation with no allowed model that no key can be issued", async () => {
    api.on("POST /api/v1/tenants", { tenant: tenant({ name: "equipe-c", allowedModels: [] }), equivalent: { cli: "jazo tenant create 'equipe-c'" } });
    render(<TenantList />);
    await screen.findByText("Équipe A");
    await userEvent.click(screen.getByRole("button", { name: "Créer un locataire" }));
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect((await screen.findByText(/Locataire « equipe-c » créé\./)).textContent).toContain(NO_ALLOWED_MODELS);
  });

  it("gives the focus back to « Créer un locataire » after cancel and after a creation", async () => {
    api.on("POST /api/v1/tenants", { tenant: tenant({ name: "equipe-c" }), equivalent: { cli: "jazo tenant create 'equipe-c'" } });
    render(<TenantList />);
    await screen.findByText("Équipe A");
    await userEvent.click(screen.getByRole("button", { name: "Créer un locataire" }));
    await userEvent.click(screen.getByRole("button", { name: "Annuler" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Créer un locataire" }));
    await userEvent.click(screen.getByRole("button", { name: "Créer un locataire" }));
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Créer un locataire" })));
  });

  it("renders a hostile display name as text, cut", async () => {
    const hostile = `<img src=x onerror="alert(1)"><script>alert(2)</script>${"A".repeat(10_000)}`;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-h", displayName: hostile })] });
    const { container } = render(<TenantList />);
    const cell = await screen.findByText(/^<img src=x onerror="alert\(1\)"><script>alert\(2\)<\/script>A+$/);
    // 80 characters, then « … » (Truncate).
    expect(Array.from(cell.textContent ?? "")).toHaveLength(81);
    expect(container.querySelector("img, script")).toBeNull();
  });

  it("shows a banner when the list cannot be read", async () => {
    api.on("GET /api/v1/tenants", apiError(503, "backend_unavailable", "Kubernetes ne répond pas."));
    render(<TenantList />);
    expect((await screen.findByRole("alert")).textContent).toContain("Kubernetes ne répond pas.");
  });

  it("reads the list again every 5 s while a tenant is not ready", async () => {
    vi.useFakeTimers();
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-c", ready: false })] });
    render(<TenantList />);
    await vi.waitFor(() => expect(screen.getByText("En préparation")).toBeTruthy());
    await pollingArmed();
    expect(api.count("GET /api/v1/tenants")).toBe(1);
    await advance(POLL_INTERVAL_MS);
    await vi.waitFor(() => expect(api.count("GET /api/v1/tenants")).toBe(2));
  });

  it("does not poll when every tenant is ready", async () => {
    vi.useFakeTimers();
    render(<TenantList />);
    await vi.waitFor(() => expect(screen.getByText("Équipe A")).toBeTruthy());
    // Settled, and no reading armed.
    await advance(0);
    expect(vi.getTimerCount()).toBe(0);
    await advance(3 * POLL_INTERVAL_MS);
    expect(api.count("GET /api/v1/tenants")).toBe(1);
  });

  it("keeps the table on screen, with a banner, when a re-read fails", async () => {
    vi.useFakeTimers();
    let n = 0;
    api.on("GET /api/v1/tenants", () => {
      n++;
      if (n > 1) {
        throw new ApiError(503, "backend_unavailable", "Le cluster est momentanément injoignable ; réessayez dans un instant.");
      }
      return { tenants: [tenant({ name: "equipe-c", displayName: "Équipe C", ready: false })] };
    });
    render(<TenantList />);
    await vi.waitFor(() => expect(screen.getByText("Équipe C")).toBeTruthy());
    await pollingArmed();
    await advance(POLL_INTERVAL_MS);
    await vi.waitFor(() => expect(screen.getByRole("alert").textContent).toContain("momentanément injoignable"));
    expect(within(table()).getByText("Équipe C")).toBeTruthy();
  });
});
