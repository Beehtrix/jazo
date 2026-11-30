// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { formatAmount } from "@/lib/format";
import { admin, apiError, authOf, chefA, createFakeApi, tenant } from "@/test-utils/fakeApi";

import { Overview } from "./Overview";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const overview = {
  costPerHour: 2.18,
  gpuAllocated: 3,
  tokensPerHour: 77_400,
  unattributedCostPerHour: 0.79,
  unattributedGpu: 1,
  modelsByPhase: { Running: 2, Pending: 1 },
  currency: "EUR",
};

const tenants = [
  tenant({ name: "default", displayName: "Locataire par défaut", usage: { month: "2026-11", tokens: 182_340 } }),
  tenant({ name: "equipe-a", displayName: "Équipe A", tokenQuotaPerMonth: 2_000_000, usage: { month: "2026-11", tokens: 500_000 } }),
  tenant({ name: "equipe-b", displayName: "Équipe B", tokenQuotaPerMonth: 500_000, quotaExceeded: true, usage: { month: "2026-11", tokens: 400_000 } }),
];

// text gives the text of el, its spaces (the narrow no-break spaces of fr-FR
// included) made plain.
function text(el: HTMLElement): string {
  return (el.textContent ?? "").replace(/\s/g, " ");
}

const plain = (s: string) => s.replace(/\s/g, " ");

function region(name: string): HTMLElement {
  return screen.getByRole("region", { name });
}

beforeEach(() => {
  api.reset();
  me = admin;
  api.on("GET /api/v1/metrics/overview", overview);
  api.on("GET /api/v1/tenants", { tenants });
});

describe("Overview of the platform administrator", () => {
  it("shows the hourly cost with its currency, GPUs, tokens, the unattributed part and the models by phase", async () => {
    render(<Overview />);
    await waitFor(() => expect(text(region("Coût horaire"))).toContain(plain(formatAmount(2.18, "EUR"))));
    expect(formatAmount(2.18, "EUR")).toContain("€");
    expect(text(region("GPU alloués"))).toContain("3");
    expect(text(region("Jetons par heure"))).toContain("77 400");
    const un = text(region("Part non attribuée"));
    expect(un).toContain(plain(formatAmount(0.79, "EUR")));
    expect(un).toContain("1 GPU");
    const phases = region("Modèles par phase");
    expect(within(phases).getByText("En service : 2")).toBeTruthy();
    expect(within(phases).getByText("En attente : 1")).toBeTruthy();
    expect(screen.getByRole("region", { name: "Commande équivalente" }).textContent).toContain("jazo status");
  });

  it("uses the currency the API returns", async () => {
    api.on("GET /api/v1/metrics/overview", { ...overview, currency: "USD" });
    render(<Overview />);
    await waitFor(() => expect(text(region("Coût horaire"))).toContain(plain(formatAmount(2.18, "USD"))));
    expect(text(region("Coût horaire"))).toContain("$");
  });

  it("shows each tenant's consumption against its quota, the bar full and « quota dépassé » when exceeded", async () => {
    render(<Overview />);
    const table = await screen.findByRole("table", { name: "Consommation des locataires" });
    await within(table).findByText("Équipe A");
    const a = within(table).getByLabelText("Part du quota de jetons du locataire equipe-a");
    expect(a.getAttribute("value")).toBe("25");
    expect(within(table).getByText("25 %")).toBeTruthy();
    const b = within(table).getByLabelText("Part du quota de jetons du locataire equipe-b");
    expect(b.getAttribute("value")).toBe("100");
    expect(within(table).getByText("quota dépassé")).toBeTruthy();
    expect(within(table).queryByLabelText("Part du quota de jetons du locataire default")).toBeNull();
    expect(within(table).getByText("sans quota")).toBeTruthy();
    expect(within(table).getByText("182 340")).toBeTruthy();
  });

  it("keeps the tenant table when Prometheus is down (503), with a banner", async () => {
    api.on("GET /api/v1/metrics/overview", apiError(503, "backend_unavailable", "Les métriques sont indisponibles (Prometheus ne répond pas)."));
    render(<Overview />);
    expect((await screen.findByRole("alert")).textContent).toContain("Prometheus ne répond pas");
    const table = await screen.findByRole("table", { name: "Consommation des locataires" });
    expect(await within(table).findByText("Équipe A")).toBeTruthy();
  });
});

describe("« Actualiser »", () => {
  it("reads the figures and the tenants again for the platform administrator", async () => {
    render(<Overview />);
    await screen.findByRole("table", { name: "Consommation des locataires" });
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(api.count("GET /api/v1/metrics/overview")).toBe(2));
    expect(api.count("GET /api/v1/tenants")).toBe(2);
  });

  it("reads every card again for a team role", async () => {
    me = chefA;
    api.on("GET /api/v1/tenants/equipe-a/metrics", { costPerHour: 0, gpuAllocated: 0, gpuQuota: null, tokensPerHour: 0, tokensUsed: 0, tokenQuota: null, currency: "EUR" });
    render(<Overview />);
    await screen.findAllByText("sans quota");
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(api.count("GET /api/v1/tenants/equipe-a/metrics")).toBe(2));
  });
});

describe("Overview of a team role", () => {
  const metricsA = { costPerHour: 0.42, gpuAllocated: 0.5, gpuQuota: null, tokensPerHour: 45_000, tokensUsed: 734_902, tokenQuota: null, currency: "EUR" };

  it("shows one card per tenant from its metrics, « sans quota » for a null quota", async () => {
    me = { ...chefA, tenants: [...chefA.tenants, { name: "equipe-b", role: "viewer" }] };
    api.on("GET /api/v1/tenants/equipe-a/metrics", metricsA);
    api.on("GET /api/v1/tenants/equipe-b/metrics", { ...metricsA, gpuQuota: 2, tokenQuota: 500_000, tokensUsed: 125_000 });
    render(<Overview />);
    const a = await screen.findByRole("region", { name: "equipe-a" });
    await waitFor(() => expect(text(a)).toContain(plain(formatAmount(0.42, "EUR"))));
    expect(within(a).getAllByText("sans quota")).toHaveLength(2);
    expect(text(a)).toContain("734 902");
    expect(text(a)).toContain("45 000");
    const b = screen.getByRole("region", { name: "equipe-b" });
    await waitFor(() => expect(text(b)).toContain("500 000"));
    expect(within(b).queryByText("sans quota")).toBeNull();
    expect(within(b).getByLabelText("Part du quota de jetons du locataire equipe-b").getAttribute("value")).toBe("25");
    expect(api.count("GET /api/v1/metrics/overview")).toBe(0);
    expect(api.count("GET /api/v1/tenants")).toBe(1);
  });

  it("takes « quota dépassé » from the tenant object, the bar from the metrics", async () => {
    me = { ...chefA, tenants: [...chefA.tenants, { name: "equipe-b", role: "viewer" }] };
    api.on("GET /api/v1/tenants", {
      tenants: [tenant({ name: "equipe-a", quotaExceeded: false }), tenant({ name: "equipe-b", quotaExceeded: true })],
    });
    api.on("GET /api/v1/tenants/equipe-a/metrics", { ...metricsA, tokenQuota: 1_000, tokensUsed: 1_000 });
    api.on("GET /api/v1/tenants/equipe-b/metrics", { ...metricsA, tokenQuota: 1_000, tokensUsed: 500 });
    render(<Overview />);
    const a = await screen.findByRole("region", { name: "equipe-a" });
    await waitFor(() => expect(within(a).getByLabelText("Part du quota de jetons du locataire equipe-a").getAttribute("value")).toBe("100"));
    expect(within(a).queryByText("quota dépassé")).toBeNull();
    const b = screen.getByRole("region", { name: "equipe-b" });
    expect(await within(b).findByText("quota dépassé")).toBeTruthy();
    expect(within(b).getByLabelText("Part du quota de jetons du locataire equipe-b").getAttribute("value")).toBe("50");
  });

  it("shows the figures without the mention when the tenants cannot be read", async () => {
    me = chefA;
    api.on("GET /api/v1/tenants", apiError(503, "backend_unavailable", "Le cluster est momentanément injoignable."));
    api.on("GET /api/v1/tenants/equipe-a/metrics", { ...metricsA, tokenQuota: 1_000, tokensUsed: 2_000 });
    render(<Overview />);
    const a = await screen.findByRole("region", { name: "equipe-a" });
    await waitFor(() => expect(text(a)).toContain("2 000"));
    expect(within(a).queryByText("quota dépassé")).toBeNull();
    expect(within(a).queryByRole("alert")).toBeNull();
  });

  it("drops « quota dépassé » when a re-read of the tenants fails, keeping the figures", async () => {
    me = chefA;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a", quotaExceeded: true })] });
    api.on("GET /api/v1/tenants/equipe-a/metrics", { ...metricsA, tokenQuota: 1_000, tokensUsed: 1_200 });
    render(<Overview />);
    const a = await screen.findByRole("region", { name: "equipe-a" });
    expect(await within(a).findByText("quota dépassé")).toBeTruthy();
    api.on("GET /api/v1/tenants", apiError(503, "backend_unavailable", "Le cluster est momentanément injoignable."));
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(api.count("GET /api/v1/tenants")).toBe(2));
    await waitFor(() => expect(within(a).queryByText("quota dépassé")).toBeNull());
    expect(text(a)).toContain("1 200");
  });

  it("shows a banner in the card when Prometheus is down", async () => {
    me = chefA;
    api.on("GET /api/v1/tenants/equipe-a/metrics", apiError(503, "backend_unavailable", "Les métriques sont indisponibles."));
    render(<Overview />);
    const a = await screen.findByRole("region", { name: "equipe-a" });
    expect((await within(a).findByRole("alert")).textContent).toContain("Les métriques sont indisponibles.");
  });
});
