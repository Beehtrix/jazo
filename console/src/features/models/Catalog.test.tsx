// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { Catalog } from "./Catalog";
import type { CatalogEntry } from "./format";

const bge: CatalogEntry = { name: "bge-m3", runtime: "llamacpp", task: "embed", minGpuMemoryGiB: 0, license: "MIT", gated: false };
const entries: CatalogEntry[] = [
  bge,
  { name: "llama-3.1-8b-instruct", runtime: "vllm", task: "chat", minGpuMemoryGiB: 16, license: "Llama 3.1 Community", gated: true },
  { name: "qwen2.5-7b-instruct-awq", runtime: "vllm", task: "chat", minGpuMemoryGiB: 10, license: "Apache-2.0", gated: false },
];

function row(name: string) {
  const table = screen.getByRole("table", { name: "Catalogue" });
  return within(table).getAllByRole("row").find((r) => within(r).queryByText(name)) as HTMLElement;
}

describe("Catalog", () => {
  it("shows name, runtime, task, minimal GPU memory and license of each entry", () => {
    render(<Catalog entries={entries} canDeploy onDeploy={() => undefined} />);
    const table = screen.getByRole("table", { name: "Catalogue" });
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual([
      "Nom",
      "Moteur",
      "Tâche",
      "Mémoire GPU minimale",
      "Licence",
      "Déploiement",
    ]);
    const qwen = row("qwen2.5-7b-instruct-awq");
    expect(within(qwen).getByText("vLLM")).toBeTruthy();
    expect(within(qwen).getByText("Conversation")).toBeTruthy();
    expect(within(qwen).getByText("10 Gio")).toBeTruthy();
    expect(within(qwen).getByText("Apache-2.0")).toBeTruthy();
    const bge = row("bge-m3");
    expect(within(bge).getByText("llama.cpp")).toBeTruthy();
    expect(within(bge).getByText("Vectorisation")).toBeTruthy();
    expect(within(bge).getByText("aucune (CPU)")).toBeTruthy();
  });

  it("marks a gated entry « accès restreint », without a deploy button", () => {
    render(<Catalog entries={entries} canDeploy onDeploy={() => undefined} />);
    const gated = row("llama-3.1-8b-instruct");
    expect(within(gated).getByText("accès restreint")).toBeTruthy();
    expect(within(gated).queryByRole("button")).toBeNull();
    expect(screen.getAllByRole("button", { name: /^Déployer/ })).toHaveLength(2);
  });

  it("gives the entry and its button to onDeploy", async () => {
    const onDeploy = vi.fn();
    render(<Catalog entries={entries} canDeploy onDeploy={onDeploy} />);
    const button = screen.getByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" });
    await userEvent.click(button);
    expect(onDeploy).toHaveBeenCalledWith(entries[2], button);
  });

  it("offers no deploy button without the right to deploy", () => {
    render(<Catalog entries={entries} canDeploy={false} onDeploy={() => undefined} />);
    expect(screen.queryAllByRole("button")).toHaveLength(0);
    expect(within(row("llama-3.1-8b-instruct")).getByText("accès restreint")).toBeTruthy();
  });

  it("renders a hostile entry as text", () => {
    const hostile = { ...bge, name: "<img src=x onerror=alert(1)>" + "A".repeat(500), license: "<script>alert(1)</script>" };
    const { container } = render(<Catalog entries={[hostile]} canDeploy onDeploy={() => undefined} />);
    expect(container.querySelector("img, script")).toBeNull();
    expect(screen.getByText("<script>alert(1)</script>")).toBeTruthy();
    expect((screen.getByRole("table").textContent ?? "").length).toBeLessThan(400);
  });
});
