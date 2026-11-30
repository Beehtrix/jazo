// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { admin, apiError, authOf, chefA, createFakeApi, lecteurA, model, tenant } from "@/test-utils/fakeApi";
import { POLL_INTERVAL_MS } from "@/lib/usePolling";
import { advance, pollingArmed } from "@/test-utils/timers";

import type { CatalogEntry, Model } from "./format";
import { ModelsScreen } from "./ModelsScreen";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const catalog: CatalogEntry[] = [
  { name: "llama-3.1-8b-instruct", runtime: "vllm", task: "chat", minGpuMemoryGiB: 16, license: "Llama 3.1 Community", gated: true },
  { name: "qwen2.5-7b-instruct-awq", runtime: "vllm", task: "chat", minGpuMemoryGiB: 10, license: "Apache-2.0", gated: false },
];
let shared: Model[];
const dedicated = [model({ name: "qwen-a", tenant: "equipe-a", shared: false, servedName: "equipe-a/qwen2.5-0.5b-instruct" })];

beforeEach(() => {
  api.reset();
  me = admin;
  shared = [model({ name: "qwen2-5-0-5b", managed: true, aliases: ["chat-default"] }), model({ name: "mistral-7b" })];
  api.on("GET /api/v1/catalog", { models: catalog });
  api.on("GET /api/v1/models", () => ({ models: shared }));
  api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" }), tenant({ name: "equipe-b" })] });
  api.on("GET /api/v1/tenants/equipe-a/models", { models: dedicated });
  api.on("GET /api/v1/tenants/equipe-b/models", { models: [] });
});

afterEach(() => {
  vi.useRealTimers();
});

const sharedTable = () => screen.getByRole("table", { name: "Modèles partagés" });
const dedicatedTable = () => screen.getByRole("table", { name: "Modèles dédiés" });

describe("ModelsScreen", () => {
  it("shows the catalogue, the shared models, the dedicated models of the tenant chosen and the read command", async () => {
    render(<ModelsScreen />);
    expect(screen.getByRole("heading", { level: 1, name: "Modèles" })).toBeTruthy();
    await waitFor(() => expect(within(sharedTable()).getByText("mistral-7b")).toBeTruthy());
    expect(within(screen.getByRole("table", { name: "Catalogue" })).getByText("qwen2.5-7b-instruct-awq")).toBeTruthy();
    await waitFor(() => expect(within(dedicatedTable()).getByText("equipe-a/qwen2.5-0.5b-instruct")).toBeTruthy());
    await userEvent.selectOptions(screen.getByLabelText("Locataire"), "equipe-b");
    await waitFor(() => expect(within(dedicatedTable()).getByText("Aucun modèle dédié à ce locataire.")).toBeTruthy());
    const hint = screen.getAllByRole("region", { name: "Commande équivalente" }).at(-1);
    expect(hint?.textContent).toContain("jazo model list");
  });

  it("deploys from the catalogue, shows the equivalent command and reads the models again", async () => {
    api.on("POST /api/v1/models", (call: { body: { name: string } }) => {
      const m = model({ name: call.body.name, model: "qwen2.5-7b-instruct-awq", phase: "Pending", replicas: { min: 1, max: 1, ready: 0 } });
      shared = [...shared, m];
      return { model: m, warnings: [], equivalent: { cli: "jazo model deploy 'qwen2.5-7b-instruct-awq' --name 'qwen2-5-7b-instruct-awq' --shared --min '1' --max '1'" } };
    });
    render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" }));
    const dialog = screen.getByRole("dialog", { name: "Déployer qwen2.5-7b-instruct-awq" }) as HTMLDialogElement;
    await userEvent.click(within(dialog).getByRole("button", { name: "Déployer" }));
    expect(await screen.findByText("Déploiement de « qwen2-5-7b-instruct-awq » demandé : le modèle démarre.")).toBeTruthy();
    expect(dialog.isConnected).toBe(true);
    expect(dialog.open).toBe(false);
    const boxes = screen.getAllByRole("region", { name: "Commande équivalente" });
    expect(boxes[0]?.textContent).toContain("jazo model deploy 'qwen2.5-7b-instruct-awq' --name 'qwen2-5-7b-instruct-awq' --shared --min '1' --max '1'");
    await waitFor(() => expect(within(sharedTable()).getByText("qwen2-5-7b-instruct-awq")).toBeTruthy());
    expect(api.count("GET /api/v1/models")).toBe(2);
  });

  it("shows the warnings of a deployment", async () => {
    api.on("POST /api/v1/models", {
      model: model({ name: "qwen2-5-7b-instruct-awq" }),
      warnings: ["Le modèle est déployé, mais les modèles autorisés du locataire n'ont pas pu être mis à jour."],
      equivalent: {},
    });
    render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Déployer" }));
    expect(await screen.findByText("Le modèle est déployé, mais les modèles autorisés du locataire n'ont pas pu être mis à jour.")).toBeTruthy();
    // No equivalent from the API: nothing invented.
    expect(screen.getAllByRole("region", { name: "Commande équivalente" })).toHaveLength(1);
  });

  it("removes a shared instance after confirmation, the dialog kept in place", async () => {
    api.on("DELETE /api/v1/models/mistral-7b", () => {
      shared = shared.filter((m) => m.name !== "mistral-7b");
      return { name: "mistral-7b", allowedModelsRemoved: ["qwen2.5-0.5b-instruct"], warnings: [], equivalent: { cli: "jazo model delete 'mistral-7b' --shared" } };
    });
    render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Retirer mistral-7b" }));
    const dialog = screen.getByRole("dialog", { name: "Retirer le modèle « mistral-7b »" }) as HTMLDialogElement;
    await userEvent.click(within(dialog).getByRole("button", { name: "Retirer" }));
    expect(await screen.findByText("Retrait du modèle « mistral-7b » demandé.")).toBeTruthy();
    expect(screen.getByText("Retiré des modèles autorisés : qwen2.5-0.5b-instruct.")).toBeTruthy();
    expect(dialog.isConnected).toBe(true);
    expect(dialog.open).toBe(false);
    expect(screen.getAllByRole("region", { name: "Commande équivalente" })[0]?.textContent).toContain("jazo model delete 'mistral-7b' --shared");
    await waitFor(() => expect(within(sharedTable()).queryByText("mistral-7b")).toBeNull());
    expect(api.count("DELETE /api/v1/models/mistral-7b")).toBe(1);
  });

  it("removes a dedicated instance through the route of its tenant", async () => {
    api.on("DELETE /api/v1/tenants/equipe-a/models/qwen-a", { name: "qwen-a", allowedModelsRemoved: [], warnings: [], equivalent: { cli: "jazo model delete 'qwen-a' --tenant 'equipe-a'" } });
    render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Retirer qwen-a" }));
    await userEvent.click(within(screen.getByRole("dialog", { name: "Retirer le modèle « qwen-a »" })).getByRole("button", { name: "Retirer" }));
    expect(await screen.findByText("Retrait du modèle « qwen-a » demandé.")).toBeTruthy();
    expect(api.count("DELETE /api/v1/tenants/equipe-a/models/qwen-a")).toBe(1);
  });

  it("shows the refusal of a removal in the dialog", async () => {
    api.on("DELETE /api/v1/models/mistral-7b", apiError(409, "conflict", "Ce modèle est géré par la plateforme (Flux) : il ne peut pas être supprimé par l'API."));
    render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Retirer mistral-7b" }));
    const dialog = screen.getByRole("dialog", { name: "Retirer le modèle « mistral-7b »" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Retirer" }));
    expect(await within(dialog).findByText("Ce modèle est géré par la plateforme (Flux) : il ne peut pas être supprimé par l'API.")).toBeTruthy();
    expect((dialog as HTMLDialogElement).open).toBe(true);
  });

  it.each([
    ["chef-a", chefA],
    ["lecteur-a", lecteurA],
  ])("gives %s the models to read, without any deploy or removal button", async (_who, m) => {
    me = m;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" })] });
    render(<ModelsScreen />);
    await waitFor(() => expect(within(dedicatedTable()).getByText("qwen-a")).toBeTruthy());
    expect(within(sharedTable()).getByText("mistral-7b")).toBeTruthy();
    expect(within(screen.getByRole("table", { name: "Catalogue" })).getByText("accès restreint")).toBeTruthy();
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Copier"]);
  });

  it("closes, never unmounts, an open dialog when the rights of the caller drop", async () => {
    const { rerender } = render(<ModelsScreen />);
    await userEvent.click(await screen.findByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" }));
    const dialog = screen.getByRole("dialog", { name: "Déployer qwen2.5-7b-instruct-awq" }) as HTMLDialogElement;
    me = chefA;
    rerender(<ModelsScreen />);
    expect(dialog.isConnected).toBe(true);
    expect(dialog.open).toBe(false);
    // The rights come back: the dialog does not open again by itself, with
    // its old target; the opener opens it.
    me = admin;
    rerender(<ModelsScreen />);
    expect(dialog.open).toBe(false);
    expect(screen.queryByRole("dialog")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" }));
    expect(dialog.open).toBe(true);
  });

  it("reads again every 5 s while an instance is not in a final phase", async () => {
    vi.useFakeTimers();
    shared = [model({ name: "mistral-7b", phase: "Pending" })];
    render(<ModelsScreen />);
    await vi.waitFor(() => expect(within(sharedTable()).getByText("En attente")).toBeTruthy());
    await pollingArmed();
    shared = [model({ name: "mistral-7b", phase: "Running" })];
    await advance(POLL_INTERVAL_MS);
    await vi.waitFor(() => expect(within(sharedTable()).getByText("En service")).toBeTruthy());
    const reads = api.count("GET /api/v1/models");
    await advance(3 * POLL_INTERVAL_MS);
    expect(api.count("GET /api/v1/models")).toBe(reads);
  });

  it("keeps the other parts when the catalogue cannot be read", async () => {
    api.on("GET /api/v1/catalog", apiError(503, "backend_unavailable", "Catalogue indisponible."));
    render(<ModelsScreen />);
    expect(await screen.findByText("Catalogue indisponible.")).toBeTruthy();
    await waitFor(() => expect(within(sharedTable()).getByText("mistral-7b")).toBeTruthy());
  });
});
