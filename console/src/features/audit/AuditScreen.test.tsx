// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { formatDateTime } from "@/lib/format";
import { admin, apiError, authOf, chefA, createFakeApi, entry, lecteurA, tenant, type AuditEntry, type Erasure } from "@/test-utils/fakeApi";
import { advance } from "@/test-utils/timers";

import { AuditScreen } from "./AuditScreen";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const NOW = "2026-11-15T10:00:00Z";
let entries: AuditEntry[];
let erasures: Erasure[];

beforeEach(() => {
  api.reset();
  me = admin;
  // Only Date is faked: the period is computed from a fixed clock, the timers
  // of Testing Library stay real.
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(NOW));
  Object.defineProperty(navigator, "clipboard", { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
  entries = [entry(), entry({ id: "chatcmpl-2", status: "failure", error_code: "429", completion_tokens: 0, end_user: "alice@equipe-a.example" })];
  erasures = [
    { tenant: "equipe-b", from: "1970-01-01T00:00:00Z", to: "2026-11-14T08:00:00Z", createdAt: "2026-11-14T08:00:00Z", status: "processed" },
    { tenant: "_platform", from: "1970-01-01T00:00:00Z", to: "2026-11-15T07:00:00Z", createdAt: "2026-11-15T07:00:00Z", status: "received" },
    { tenant: "", from: "2026-11-01T00:00:00Z", to: "2026-11-02T00:00:00Z", createdAt: "2026-11-03T00:00:00Z", status: "unknown" },
  ];
  api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "default" }), tenant({ name: "equipe-a" })] });
  api.on("GET /api/v1/audit?*", () => ({ entries }));
  api.on("GET /api/v1/audit/erasures", () => ({ erasures }));
});

afterEach(() => {
  vi.useRealTimers();
});

const auditCalls = () => api.calls.filter((c) => c.path.startsWith("/api/v1/audit?"));
const lastParams = () => Object.fromEntries(new URL(auditCalls().at(-1)?.path ?? "", "http://console.test").searchParams);
// command is the text of the first « Commande équivalente » (the journal's).
const command = () => screen.getAllByRole("region", { name: "Commande équivalente" })[0]?.querySelector("code")?.textContent;
const journal = () => screen.getByRole("table", { name: "Journal d'audit" });
const optionLabels = (label: string) => Array.from((screen.getByLabelText(label) as HTMLSelectElement).options).map((o) => o.textContent);
const optionValues = (label: string) => Array.from((screen.getByLabelText(label) as HTMLSelectElement).options).map((o) => o.value);

describe("AuditScreen for the platform administrator", () => {
  it("offers every tenant, the calls without a team, status, model, end user, period and count", async () => {
    render(<AuditScreen />);
    expect(screen.getByRole("heading", { level: 1, name: "Journal d'audit" })).toBeTruthy();
    await waitFor(() => expect(optionValues("Locataire")).toEqual(["", "_platform", "default", "equipe-a"]));
    expect(optionLabels("Locataire")).toEqual(["Tous", "Appels sans équipe", "default", "equipe-a"]);
    expect(optionLabels("Statut")).toEqual(["Tous", "Succès", "Échec"]);
    expect(screen.getByLabelText("Modèle demandé")).toBeTruthy();
    // The bound of the API on end_user (internal/audit: 1 to 254 characters).
    expect((screen.getByLabelText("Utilisateur final") as HTMLInputElement).maxLength).toBe(254);
    expect(optionLabels("Période")).toEqual(["1 h", "24 h", "7 jours", "30 jours"]);
    expect(optionLabels("Nombre d'entrées")).toEqual(["100", "500", "1\u202f000"]);
  });

  it("reads the last hour of every tenant on first display, with only the filled parameters", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(within(journal()).getAllByRole("row")).toHaveLength(3));
    expect(auditCalls()).toHaveLength(1);
    expect(lastParams()).toEqual({ since: "2026-11-15T09:00:00Z", until: NOW, limit: "100" });
    expect(screen.getAllByRole("region", { name: "Commande équivalente" })[0]?.querySelector("code")?.textContent).toBe(`jazo audit --since 1h --until ${NOW}`);
  });

  it("shows hour, tenant, key, requested and served model, tokens, latency, status, error code and end user", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(within(journal()).getAllByRole("row")).toHaveLength(3));
    expect(within(journal()).getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Heure",
      "Locataire",
      "Clé",
      "Modèle demandé",
      "Modèle servi",
      "Jetons (entrée / sortie)",
      "Latence",
      "Statut",
      "Code d'erreur",
      "Utilisateur final",
    ]);
    const [, ok, failed] = within(journal()).getAllByRole("row");
    expect(within(ok as HTMLElement).getAllByRole("cell").map((c) => c.textContent)).toEqual([
      formatDateTime("2026-11-15T09:30:00Z"),
      "equipe-a",
      "tenant-equipe-a/app-web",
      "chat-default",
      "qwen2.5-0.5b-instruct",
      "40 / 25",
      "1 250 ms",
      "Succès",
      "—",
      "—",
    ]);
    const cells = within(failed as HTMLElement).getAllByRole("cell").map((c) => c.textContent);
    expect(cells.slice(5)).toEqual(["40 / 0", "1 250 ms", "Échec", "429", "alice@equipe-a.example"]);
  });

  it("reads again on « Actualiser » only, with the filters chosen, and never by itself", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(auditCalls()).toHaveLength(1));
    await waitFor(() => expect(optionValues("Locataire")).toContain("equipe-a"));
    await userEvent.selectOptions(screen.getByLabelText("Locataire"), "_platform");
    await userEvent.selectOptions(screen.getByLabelText("Statut"), "failure");
    await userEvent.type(screen.getByLabelText("Modèle demandé"), "chat-default");
    await userEvent.type(screen.getByLabelText("Utilisateur final"), "alice@equipe-a.example");
    await userEvent.selectOptions(screen.getByLabelText("Période"), "30 jours");
    await userEvent.selectOptions(screen.getByLabelText("Nombre d'entrées"), "1\u202f000");
    expect(auditCalls()).toHaveLength(1);
    // The command describes the read shown, not the form being filled.
    expect(command()).toBe(`jazo audit --since 1h --until ${NOW}`);

    vi.setSystemTime(new Date("2026-11-15T10:05:00Z"));
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(auditCalls()).toHaveLength(2));
    expect(lastParams()).toEqual({
      tenant: "_platform",
      status: "failure",
      model: "chat-default",
      end_user: "alice@equipe-a.example",
      since: "2026-10-16T10:05:00Z",
      until: "2026-11-15T10:05:00Z",
      limit: "1000",
    });
    expect(command()).toBe(
      "jazo audit --tenant '_platform' --status failure --model 'chat-default' --end-user 'alice@equipe-a.example' --since 720h --until 2026-11-15T10:05:00Z --limit 1000",
    );

    // The same filters, the same second: still read again.
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(auditCalls()).toHaveLength(3));
  });

  it("renders hostile values as text, cut", async () => {
    const hostile = `<img src=x onerror="alert(1)"><script>alert(2)</script>${"A".repeat(10_000)}`;
    entries = [entry({ id: hostile, key: hostile, model: hostile, served_model: hostile, error_code: hostile, end_user: hostile, status: "failure", tenant: "equipe-a" })];
    const { container } = render(<AuditScreen />);
    await waitFor(() => expect(within(journal()).getAllByRole("row")).toHaveLength(2));
    const cells = within(journal()).getAllByText(/^<img src=x onerror="alert\(1\)"><script>alert\(2\)<\/script>A+$/);
    expect(cells).toHaveLength(5);
    for (const c of cells) {
      expect(Array.from(c.textContent ?? "").length).toBeLessThanOrEqual(81);
    }
    expect(container.querySelector("main img, table img, table script, img, script")).toBeNull();
  });

  it("shows the message of a 400 of the API", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(auditCalls()).toHaveLength(1));
    api.on("GET /api/v1/audit?*", apiError(400, "invalid_request", "Paramètre model invalide."));
    await userEvent.type(screen.getByLabelText("Modèle demandé"), "mod èle");
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Paramètre model invalide.");
    expect(screen.queryByRole("table", { name: "Journal d'audit" })).toBeNull();
    expect(lastParams().model).toBe("mod èle");
  });

  it("shows a banner when the journal is unreachable (503)", async () => {
    api.on("GET /api/v1/audit?*", apiError(503, "backend_unavailable", "Le journal d'audit est momentanément injoignable ; réessayez dans un instant."));
    api.on("GET /api/v1/audit/erasures", apiError(503, "backend_unavailable", "Le journal d'audit est momentanément injoignable ; réessayez dans un instant."));
    render(<AuditScreen />);
    await waitFor(() => expect(screen.getAllByRole("alert")).toHaveLength(2));
    for (const a of screen.getAllByRole("alert")) {
      expect(a.textContent).toContain("Le journal d'audit est momentanément injoignable");
    }
    expect(screen.queryByRole("table", { name: "Journal d'audit" })).toBeNull();
    // The filters stay usable: « Actualiser » reads again, the banner stays.
    expect(auditCalls()).toHaveLength(1);
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(auditCalls()).toHaveLength(2));
    await waitFor(() => expect(api.count("GET /api/v1/audit/erasures")).toBe(2));
    await waitFor(() => expect(screen.getAllByRole("alert")).toHaveLength(2));
    expect(screen.getAllByRole("alert")[0]?.textContent).toContain("Le journal d'audit est momentanément injoignable ; réessayez dans un instant.");
  });

  it("lists the erasure requests read-only, with the command as text and no button", async () => {
    render(<AuditScreen />);
    const section = await screen.findByRole("region", { name: "Demandes d'effacement" });
    const table = await within(section).findByRole("table", { name: "Demandes d'effacement" });
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Locataire", "Période effacée", "Demandée le", "Statut"]);
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell")[0]?.textContent)).toEqual(["equipe-b", "Appels sans équipe", "demande hors de jazo audit erase"]);
    expect(rows.map((r) => within(r).getAllByRole("cell")[3]?.textContent)).toEqual(["Traitée", "Reçue", "Inconnu"]);
    expect(within(rows[0] as HTMLElement).getAllByRole("cell")[1]?.textContent).toBe(`jusqu'au ${formatDateTime("2026-11-14T08:00:00Z")}`);
    expect(within(rows[2] as HTMLElement).getAllByRole("cell")[1]?.textContent).toBe(
      `du ${formatDateTime("2026-11-01T00:00:00Z")} au ${formatDateTime("2026-11-02T00:00:00Z")}`,
    );
    expect(within(section).getByText("jazo audit erase --tenant <nom>")).toBeTruthy();
    expect(within(section).getAllByRole("button").map((b) => b.textContent)).toEqual(["Copier"]);
    expect(within(section).getByRole("region", { name: "Commande équivalente" }).textContent).toContain("jazo audit erasures");
    expect(api.calls.filter((c) => c.method !== "GET")).toEqual([]);
  });

  it("reads the erasures again with « Actualiser »", async () => {
    render(<AuditScreen />);
    await screen.findByRole("table", { name: "Demandes d'effacement" });
    expect(api.count("GET /api/v1/audit/erasures")).toBe(1);
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(api.count("GET /api/v1/audit/erasures")).toBe(2));
  });
});

describe("AuditScreen for a tenant administrator", () => {
  beforeEach(() => {
    me = chefA;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" })] });
    entries = [entry()];
  });

  it("offers her tenants only, without « Tous », without end user field nor column", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(within(journal()).getAllByRole("row")).toHaveLength(2));
    expect(optionLabels("Locataire")).toEqual(["equipe-a"]);
    expect(screen.queryByLabelText("Utilisateur final")).toBeNull();
    expect(within(journal()).queryByRole("columnheader", { name: "Utilisateur final" })).toBeNull();
    expect(lastParams()).toEqual({ tenant: "equipe-a", since: "2026-11-15T09:00:00Z", until: NOW, limit: "100" });
    expect(command()).toBe(`jazo audit --tenant 'equipe-a' --since 1h --until ${NOW}`);
  });

  it("never sends end_user and never reads the erasures", async () => {
    render(<AuditScreen />);
    await waitFor(() => expect(auditCalls()).toHaveLength(1));
    await userEvent.selectOptions(screen.getByLabelText("Statut"), "success");
    await userEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await waitFor(() => expect(auditCalls()).toHaveLength(2));
    expect(api.calls.some((c) => c.path.includes("end_user"))).toBe(false);
    expect(command()).toBe("jazo audit --tenant 'equipe-a' --status success --since 1h --until 2026-11-15T10:00:00Z");
    expect(command()).not.toContain("--end-user");
    expect(api.count("GET /api/v1/audit/erasures")).toBe(0);
    expect(screen.queryByRole("region", { name: "Demandes d'effacement" })).toBeNull();
  });

  it("leaves out the tenants she only views", async () => {
    me = { ...chefA, tenants: [{ name: "equipe-a", role: "tenant-admin" }, { name: "equipe-b", role: "viewer" }] };
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" }), tenant({ name: "equipe-b" })] });
    render(<AuditScreen />);
    await waitFor(() => expect(auditCalls()).toHaveLength(1));
    expect(optionValues("Locataire")).toEqual(["equipe-a"]);
  });

  it("shows « Introuvable » and calls nothing for a viewer", async () => {
    me = lecteurA;
    render(<AuditScreen />);
    expect(screen.getByRole("heading", { level: 1, name: "Introuvable" })).toBeTruthy();
    await new Promise((r) => setTimeout(r, 20));
    expect(api.calls).toEqual([]);
  });
});

describe("AuditScreen without polling", () => {
  it("does not read the journal again as time passes", async () => {
    vi.useRealTimers();
    vi.useFakeTimers();
    vi.setSystemTime(new Date(NOW));
    render(<AuditScreen />);
    await vi.waitFor(() => expect(auditCalls()).toHaveLength(1));
    await vi.waitFor(() => expect(api.count("GET /api/v1/audit/erasures")).toBe(1));
    await advance(30 * 60_000);
    expect(auditCalls()).toHaveLength(1);
    expect(api.count("GET /api/v1/audit/erasures")).toBe(1);
    expect(vi.getTimerCount()).toBe(0);
    fireEvent.click(screen.getByRole("button", { name: "Actualiser" }));
    await vi.waitFor(() => expect(auditCalls()).toHaveLength(2));
  });
});
