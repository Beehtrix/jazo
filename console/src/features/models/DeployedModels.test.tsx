// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { model } from "@/test-utils/fakeApi";

import { DeployedModels } from "./DeployedModels";

const shared = [
  model({ name: "mistral-7b", model: "mistral-7b-instruct-v0.3-awq", servedName: "mistral-7b-instruct-v0.3-awq", runtime: "vllm", gpu: { fraction: "", count: 1 }, phase: "Pending", replicas: { min: 1, max: 3, ready: 0 } }),
  model({ name: "qwen2-5-0-5b", aliases: ["chat-default"], managed: true }),
  model({ name: "qwen-half", runtime: "vllm", gpu: { fraction: "0.5", count: 0 }, aliases: ["rapide"], aliasConflict: true }),
];

function row(name: string) {
  const table = screen.getByRole("table", { name: "Modèles partagés" });
  return within(table).getAllByRole("row").find((r) => within(r).queryByText(name, { exact: true })) as HTMLElement;
}

describe("DeployedModels", () => {
  it("shows phase, ready replicas over requested ones, the served name and the GPU", () => {
    render(<DeployedModels caption="Modèles partagés" models={shared} canRemove onRemove={() => undefined} />);
    const table = screen.getByRole("table", { name: "Modèles partagés" });
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Instance",
      "Nom d'appel",
      "Modèle du catalogue",
      "Phase",
      "Répliques prêtes",
      "GPU par réplique",
      "Alias",
      "Action",
    ]);
    const mistral = row("mistral-7b");
    expect(within(mistral).getByText("En attente")).toBeTruthy();
    expect(within(mistral).getByText("0 / 1 (jusqu'à 3)")).toBeTruthy();
    expect(within(mistral).getAllByText("mistral-7b-instruct-v0.3-awq")).toHaveLength(2);
    expect(within(mistral).getByText("1 GPU")).toBeTruthy();
    const qwen = row("qwen2-5-0-5b");
    expect(within(qwen).getByText("En service")).toBeTruthy();
    expect(within(qwen).getByText("1 / 1")).toBeTruthy();
    expect(within(qwen).getByText("chat-default")).toBeTruthy();
    expect(within(row("qwen-half")).getByText("0,5 GPU")).toBeTruthy();
  });

  it("shows a dedicated instance under the name its callers use", () => {
    const dedicated = model({ name: "qwen-a", tenant: "equipe-a", shared: false, servedName: "equipe-a/qwen2.5-0.5b-instruct" });
    render(<DeployedModels caption="Modèles dédiés" models={[dedicated]} canRemove={false} onRemove={() => undefined} />);
    expect(screen.getByText("equipe-a/qwen2.5-0.5b-instruct")).toBeTruthy();
  });

  it("flags an alias conflict", () => {
    render(<DeployedModels caption="Modèles partagés" models={shared} canRemove onRemove={() => undefined} />);
    expect(within(row("qwen-half")).getByText("conflit d'alias")).toBeTruthy();
    expect(within(row("qwen2-5-0-5b")).queryByText("conflit d'alias")).toBeNull();
  });

  it("offers no removal of an instance the platform manages", async () => {
    const onRemove = vi.fn();
    render(<DeployedModels caption="Modèles partagés" models={shared} canRemove onRemove={onRemove} />);
    expect(within(row("qwen2-5-0-5b")).queryByRole("button")).toBeNull();
    expect(within(row("qwen2-5-0-5b")).getByText("géré par la plateforme")).toBeTruthy();
    const button = within(row("mistral-7b")).getByRole("button", { name: "Retirer mistral-7b" });
    await userEvent.click(button);
    expect(onRemove).toHaveBeenCalledWith(shared[0], button);
  });

  it("offers no removal without the right to deploy", () => {
    render(<DeployedModels caption="Modèles partagés" models={shared} canRemove={false} onRemove={() => undefined} />);
    expect(screen.queryAllByRole("button")).toHaveLength(0);
  });

  it("says when there is no instance", () => {
    render(<DeployedModels caption="Modèles dédiés" models={[]} canRemove onRemove={() => undefined} empty="Aucun modèle dédié." />);
    expect(screen.getByText("Aucun modèle dédié.")).toBeTruthy();
  });
});
