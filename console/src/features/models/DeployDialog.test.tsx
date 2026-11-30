// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { apiError, createFakeApi, model } from "@/test-utils/fakeApi";

import { DeployDialog } from "./DeployDialog";
import type { CatalogEntry } from "./format";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

const vllm: CatalogEntry = { name: "qwen2.5-7b-instruct-awq", runtime: "vllm", task: "chat", minGpuMemoryGiB: 10, license: "Apache-2.0", gated: false };
const llamacpp: CatalogEntry = { name: "qwen2.5-0.5b-instruct", runtime: "llamacpp", task: "chat", minGpuMemoryGiB: 0, license: "Apache-2.0", gated: false };

const answer = {
  model: model({ name: "qwen2-5-7b-instruct-awq", model: vllm.name, phase: "Pending" }),
  warnings: [],
  equivalent: { cli: "jazo model deploy 'qwen2.5-7b-instruct-awq' --name 'qwen2-5-7b-instruct-awq' --shared --min '1' --max '1'" },
};

beforeEach(() => {
  api.reset();
});

function open(entry: CatalogEntry, onDeployed = vi.fn(), onClose = vi.fn()) {
  render(<DeployDialog open entry={entry} tenants={["equipe-a", "equipe-b"]} onClose={onClose} onDeployed={onDeployed} />);
  return { onDeployed, onClose };
}

const dialog = () => screen.getByRole("dialog", { name: /^Déployer / , hidden: true });
const submit = () => screen.getByRole("button", { name: "Déployer", hidden: true });

describe("DeployDialog", () => {
  it("is a <dialog> with the fields of a vLLM model, the instance name proposed", () => {
    open(vllm);
    expect(dialog().tagName).toBe("DIALOG");
    expect(screen.getByRole("dialog", { name: "Déployer qwen2.5-7b-instruct-awq", hidden: true })).toBeTruthy();
    expect((screen.getByLabelText("Nom de l'instance") as HTMLInputElement).value).toBe("qwen2-5-7b-instruct-awq");
    expect(document.activeElement).toBe(screen.getByLabelText("Nom de l'instance"));
    const target = screen.getByLabelText("Destination") as HTMLSelectElement;
    expect(Array.from(target.options).map((o) => o.textContent)).toEqual([
      "Partagé (tous les locataires autorisés)",
      "Dédié à equipe-a",
      "Dédié à equipe-b",
    ]);
    expect(screen.getByLabelText("Fraction de GPU")).toBeTruthy();
    expect(screen.getByLabelText("Nombre de GPU")).toBeTruthy();
    expect((screen.getByLabelText("Répliques minimales") as HTMLInputElement).value).toBe("1");
    expect((screen.getByLabelText("Répliques maximales") as HTMLInputElement).value).toBe("1");
  });

  it("has no GPU field for a llama.cpp model", () => {
    open(llamacpp);
    expect(screen.queryByLabelText("Fraction de GPU")).toBeNull();
    expect(screen.queryByLabelText("Nombre de GPU")).toBeNull();
  });

  it("refuses a GPU fraction and a GPU count together, without any call", async () => {
    open(vllm);
    await userEvent.type(screen.getByLabelText("Fraction de GPU"), "0.5");
    await userEvent.type(screen.getByLabelText("Nombre de GPU"), "1");
    await userEvent.click(submit());
    expect(screen.getByText("La fraction et le nombre de GPU sont exclusifs : n'indiquez que l'un des deux.")).toBeTruthy();
    expect(screen.getByLabelText("Nombre de GPU").getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(screen.getByLabelText("Nombre de GPU"));
    expect(api.calls).toHaveLength(0);
  });

  it("wants the fraction as 0.xx and the maximum at least the minimum", async () => {
    open(vllm);
    await userEvent.type(screen.getByLabelText("Fraction de GPU"), "1.5");
    const max = screen.getByLabelText("Répliques maximales");
    await userEvent.clear(screen.getByLabelText("Répliques minimales"));
    await userEvent.type(screen.getByLabelText("Répliques minimales"), "3");
    await userEvent.clear(max);
    await userEvent.type(max, "2");
    await userEvent.click(submit());
    expect(screen.getByText(/^La fraction de GPU s'écrit 0\.xx/)).toBeTruthy();
    expect(screen.getByText("Le nombre maximal de répliques doit être supérieur ou égal au minimal (3).")).toBeTruthy();
    expect(api.calls).toHaveLength(0);
  });

  it("deploys a shared instance with the values given, once on a double click", async () => {
    let release: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/models", () => new Promise((r) => (release = r)));
    const { onDeployed } = open(vllm);
    await userEvent.type(screen.getByLabelText("Fraction de GPU"), "0.5");
    await userEvent.clear(screen.getByLabelText("Répliques maximales"));
    await userEvent.type(screen.getByLabelText("Répliques maximales"), "2");
    await userEvent.dblClick(submit());
    expect(api.count("POST /api/v1/models")).toBe(1);
    expect((submit() as HTMLButtonElement).disabled).toBe(true);
    expect(api.calls[0]?.body).toEqual({ model: vllm.name, name: "qwen2-5-7b-instruct-awq", gpuFraction: "0.5", minReplicas: 1, maxReplicas: 2 });
    release(answer);
    await waitFor(() => expect(onDeployed).toHaveBeenCalledWith(answer));
  });

  it("deploys a dedicated instance in the tenant chosen, without GPU fields for llama.cpp", async () => {
    api.on("POST /api/v1/tenants/equipe-b/models", answer);
    const { onDeployed } = open(llamacpp);
    await userEvent.selectOptions(screen.getByLabelText("Destination"), "equipe-b");
    await userEvent.click(submit());
    await waitFor(() => expect(onDeployed).toHaveBeenCalledTimes(1));
    expect(api.calls[0]?.body).toEqual({ model: llamacpp.name, name: "qwen2-5-0-5b-instruct", minReplicas: 1, maxReplicas: 1 });
  });

  it("omits an empty instance name from the request, the API taking its default", async () => {
    api.on("POST /api/v1/models", answer);
    const { onDeployed } = open(vllm);
    expect(screen.getByText(/vide : le nom par défaut, « qwen2-5-7b-instruct-awq »/)).toBeTruthy();
    await userEvent.clear(screen.getByLabelText("Nom de l'instance"));
    await userEvent.click(submit());
    await waitFor(() => expect(onDeployed).toHaveBeenCalledTimes(1));
    expect(api.calls[0]?.body).toEqual({ model: vllm.name, minReplicas: 1, maxReplicas: 1 });
  });

  it("cuts a long entry name in its title", () => {
    open({ ...vllm, name: "m".repeat(300) });
    const title = screen.getByRole("heading", { level: 2, hidden: true });
    expect((title.textContent ?? "").length).toBeLessThan(120);
  });

  it("shows the refusal of the API in the dialog and stays open", async () => {
    api.on("POST /api/v1/models", apiError(409, "conflict", "Une instance de ce nom existe déjà."));
    const { onDeployed } = open(vllm);
    await userEvent.click(submit());
    expect(await screen.findByText("Une instance de ce nom existe déjà.")).toBeTruthy();
    expect(onDeployed).not.toHaveBeenCalled();
    expect((dialog() as HTMLDialogElement).open).toBe(true);
    expect((submit() as HTMLButtonElement).disabled).toBe(false);
  });

  it("closes on Annuler", async () => {
    const { onClose } = open(vllm);
    await userEvent.click(screen.getByRole("button", { name: "Annuler", hidden: true }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
