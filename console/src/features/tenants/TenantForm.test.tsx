// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { apiError, createFakeApi, tenant } from "@/test-utils/fakeApi";

import { NO_ALLOWED_MODELS } from "./format";
import { TenantForm } from "./TenantForm";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));

const written = (name: string) => ({ tenant: tenant({ name }), equivalent: { cli: `jazo tenant create '${name}'` } });

beforeEach(() => {
  api.reset();
});

describe("TenantForm, creation", () => {
  it("puts the keyboard on its first field", () => {
    render(<TenantForm mode="create" onDone={vi.fn()} />);
    expect(document.activeElement).toBe(screen.getByLabelText("Nom"));
  });

  it.each([
    ["A", "étiquette DNS"],
    ["a/b", "étiquette DNS"],
    ["", "étiquette DNS"],
    ["x".repeat(57), "une étiquette DNS de 56 caractères au plus"],
    ["platform-admins", "réservé aux administrateurs de la plateforme"],
  ])("refuses the name %j before any call", async (name, message) => {
    const onDone = vi.fn();
    render(<TenantForm mode="create" onDone={onDone} />);
    const input = screen.getByLabelText("Nom");
    if (name) {
      await userEvent.type(input, name);
    }
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect(screen.getByText(new RegExp(message))).toBeTruthy();
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(api.calls).toEqual([]);
    expect(onDone).not.toHaveBeenCalled();
  });

  it("puts the keyboard on the first invalid field after a refused submit", async () => {
    render(<TenantForm mode="create" onDone={vi.fn()} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "-1");
    await userEvent.type(screen.getByLabelText("Quota de GPU"), "abc");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect(document.activeElement).toBe(q);
    await userEvent.clear(screen.getByLabelText("Nom"));
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect(document.activeElement).toBe(screen.getByLabelText("Nom"));
    expect(api.calls).toEqual([]);
  });

  it.each(["-1", "1.5", "abc", ""])("refuses the token quota %j before any call", async (quota) => {
    render(<TenantForm mode="create" onDone={vi.fn()} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    if (quota) {
      await userEvent.type(q, quota);
    }
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect(screen.getByText("Le quota de jetons doit être un nombre entier positif ou nul.")).toBeTruthy();
    expect(api.calls).toEqual([]);
  });

  it("creates the tenant with the values typed, then gives the answer", async () => {
    api.on("POST /api/v1/tenants", written("equipe-c"));
    const onDone = vi.fn();
    render(<TenantForm mode="create" onDone={onDone} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.type(screen.getByLabelText("Nom affiché"), "Équipe C");
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "1000000");
    await userEvent.type(screen.getByLabelText("Quota de GPU"), "0.5");
    await userEvent.type(screen.getByLabelText("Modèles autorisés"), "chat-default{enter}mistral-7b-instruct-v0.3-awq");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledWith(written("equipe-c")));
    expect(api.calls).toEqual([
      {
        method: "POST",
        path: "/api/v1/tenants",
        body: { name: "equipe-c", displayName: "Équipe C", tokenQuotaPerMonth: 1_000_000, gpuQuota: "0.5", allowedModels: ["chat-default", "mistral-7b-instruct-v0.3-awq"] },
      },
    ]);
  });

  it("says in its hint that no key can be issued without an allowed model, without requiring one", () => {
    render(<TenantForm mode="create" onDone={vi.fn()} />);
    const models = screen.getByLabelText("Modèles autorisés");
    const hint = document.getElementById((models.getAttribute("aria-describedby") ?? "").split(" ")[0] ?? "");
    expect(hint?.textContent).toContain("aucune clé ne peut être émise");
    expect(hint?.textContent).not.toContain("facultatif");
  });

  it("warns, without blocking, when created with no allowed model", async () => {
    let finish: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/tenants", () => new Promise((r) => (finish = r)));
    const onDone = vi.fn();
    render(<TenantForm mode="create" onDone={onDone} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    expect(api.count("POST /api/v1/tenants")).toBe(1);
    const models = screen.getByLabelText("Modèles autorisés");
    expect(models.getAttribute("aria-invalid")).toBeNull();
    const described = (models.getAttribute("aria-describedby") ?? "").split(" ").map((id) => document.getElementById(id)?.textContent);
    expect(described).toContain(NO_ALLOWED_MODELS);
    finish(written("equipe-c"));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
  });

  it("sends only the name and the quota when nothing else is typed", async () => {
    api.on("POST /api/v1/tenants", written("equipe-c"));
    render(<TenantForm mode="create" onDone={vi.fn()} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    await waitFor(() => expect(api.calls).toHaveLength(1));
    expect(api.calls[0]?.body).toEqual({ name: "equipe-c", tokenQuotaPerMonth: 0 });
  });

  it("sends once and keeps the button disabled while the request runs", async () => {
    let finish: (v: unknown) => void = () => undefined;
    api.on("POST /api/v1/tenants", () => new Promise((r) => (finish = r)));
    const onDone = vi.fn();
    render(<TenantForm mode="create" onDone={onDone} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-c");
    const button = screen.getByRole("button", { name: "Créer le locataire" });
    await userEvent.dblClick(button);
    await userEvent.type(screen.getByLabelText("Nom"), "{enter}");
    expect(api.count("POST /api/v1/tenants")).toBe(1);
    expect((button as HTMLButtonElement).disabled).toBe(true);
    finish(written("equipe-c"));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect((button as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows the French message of a 409 as text", async () => {
    api.on("POST /api/v1/tenants", apiError(409, "conflict", "Le locataire « <b>equipe-a</b> » existe déjà."));
    const onDone = vi.fn();
    render(<TenantForm mode="create" onDone={onDone} />);
    await userEvent.type(screen.getByLabelText("Nom"), "equipe-a");
    await userEvent.click(screen.getByRole("button", { name: "Créer le locataire" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Le locataire « <b>equipe-a</b> » existe déjà.");
    expect(alert.querySelector("b")).toBeNull();
    expect(onDone).not.toHaveBeenCalled();
  });
});

describe("TenantForm, modification", () => {
  const current = tenant({ name: "equipe-a", displayName: "Équipe A", gpuQuota: "1", tokenQuotaPerMonth: 2_000_000, allowedModels: ["chat-default", "equipe-a/qwen2.5-0.5b-instruct"] });

  it("starts from the current values, without a name field", () => {
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    expect(screen.queryByLabelText("Nom")).toBeNull();
    expect((screen.getByLabelText("Nom affiché") as HTMLInputElement).value).toBe("Équipe A");
    expect((screen.getByLabelText("Quota de jetons par mois") as HTMLInputElement).value).toBe("2000000");
    expect((screen.getByLabelText("Quota de GPU") as HTMLInputElement).value).toBe("1");
    expect((screen.getByLabelText("Modèles autorisés") as HTMLTextAreaElement).value).toBe("chat-default\nequipe-a/qwen2.5-0.5b-instruct");
  });

  it("never sends an empty list of allowed models", async () => {
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    await userEvent.clear(screen.getByLabelText("Modèles autorisés"));
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(screen.getByText("Gardez au moins un modèle autorisé : une liste vide révoquerait toutes les clés du locataire.")).toBeTruthy();
    expect(api.calls).toEqual([]);
  });

  it("refuses to clear the GPU quota, which the API cannot remove", async () => {
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    await userEvent.clear(screen.getByLabelText("Quota de GPU"));
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(screen.getByText(/ne peut pas être retiré depuis la console/)).toBeTruthy();
    expect(api.calls).toEqual([]);
  });

  it("sends the changed fields only", async () => {
    api.on("PATCH /api/v1/tenants/equipe-a", { tenant: { ...current, tokenQuotaPerMonth: 3_000_000 }, equivalent: {} });
    const onDone = vi.fn();
    render(<TenantForm mode="edit" tenant={current} onDone={onDone} />);
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "3000000");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(api.calls).toEqual([{ method: "PATCH", path: "/api/v1/tenants/equipe-a", body: { tokenQuotaPerMonth: 3_000_000 } }]);
  });

  it("compares with the tenant as the form opened: a field changed elsewhere meanwhile, untouched here, is not sent back", async () => {
    api.on("PATCH /api/v1/tenants/equipe-a", { tenant: { ...current, displayName: "Équipe A bis" }, equivalent: {} });
    const onDone = vi.fn();
    const view = render(<TenantForm mode="edit" tenant={current} onDone={onDone} />);
    // The screen behind reads the tenant again: its quota was changed elsewhere.
    view.rerender(<TenantForm mode="edit" tenant={{ ...current, tokenQuotaPerMonth: 9_000_000 }} onDone={onDone} />);
    await userEvent.type(screen.getByLabelText("Nom affiché"), " bis");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(api.calls).toEqual([{ method: "PATCH", path: "/api/v1/tenants/equipe-a", body: { displayName: "Équipe A bis" } }]);
  });

  it("says so, without a call, when nothing changed", async () => {
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(screen.getByText("Aucune modification à enregistrer.")).toBeTruthy();
    expect(api.calls).toEqual([]);
  });

  it("shows the message of a 409 (tenant applied by Flux)", async () => {
    api.on("PATCH /api/v1/tenants/equipe-a", apiError(409, "conflict", "Ce locataire est géré par la plateforme (Flux) : il ne peut pas être modifié par l'API."));
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    await userEvent.type(screen.getByLabelText("Nom affiché"), " bis");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect((await screen.findByRole("alert")).textContent).toContain("géré par la plateforme (Flux)");
  });

  it("keeps an empty list it did not change out of the request", async () => {
    const open = tenant({ name: "equipe-o", allowedModels: [] });
    api.on("PATCH /api/v1/tenants/equipe-o", { tenant: { ...open, tokenQuotaPerMonth: 10 }, equivalent: {} });
    render(<TenantForm mode="edit" tenant={open} onDone={vi.fn()} />);
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "10");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => expect(api.calls).toHaveLength(1));
    expect(api.calls[0]?.body).toEqual({ tokenQuotaPerMonth: 10 });
  });

  it("checks only the fields that changed: a hostile display name set outside the API does not block a quota change", async () => {
    const hostile = tenant({
      name: "hostile",
      displayName: "<script>alert(1)</script>\u202egnp.exe" + "A".repeat(10_000),
      allowedModels: ["Nom invalide"],
    });
    api.on("PATCH /api/v1/tenants/hostile", { tenant: { ...hostile, tokenQuotaPerMonth: 5 }, equivalent: {} });
    const onDone = vi.fn();
    render(<TenantForm mode="edit" tenant={hostile} onDone={onDone} />);
    const q = screen.getByLabelText("Quota de jetons par mois");
    await userEvent.clear(q);
    await userEvent.type(q, "5");
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(api.calls).toEqual([{ method: "PATCH", path: "/api/v1/tenants/hostile", body: { tokenQuotaPerMonth: 5 } }]);
  });

  it("still checks a changed display name", async () => {
    render(<TenantForm mode="edit" tenant={current} onDone={vi.fn()} />);
    await userEvent.type(screen.getByLabelText("Nom affiché"), "{End}" + "x".repeat(130));
    await userEvent.click(screen.getByRole("button", { name: "Enregistrer" }));
    expect(screen.getByText("Le nom affiché tient en 128 caractères au plus, sans caractère de contrôle ni de mise en forme.")).toBeTruthy();
    expect(api.calls).toEqual([]);
  });
});
