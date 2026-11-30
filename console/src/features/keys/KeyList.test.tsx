// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { formatDateTime } from "@/lib/format";
import { documentHolds } from "@/test-utils/dom";
import { admin, apiError, authOf, chefA, createFakeApi, key, lecteurA, tenant, type Key } from "@/test-utils/fakeApi";

import { NO_ALLOWED_MODELS } from "../tenants/format";
import { KeyList } from "./KeyList";

const api = createFakeApi();
vi.mock("@/api/client", () => ({ apiFetch: (p: string, i?: object) => api.fetch(p, i) }));
let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => authOf(me) }));

const CANARY = "sk-canary-7f3a9c1e5b2d4086";
let keysA: Key[];

beforeEach(() => {
  api.reset();
  me = chefA;
  Object.defineProperty(navigator, "clipboard", { value: { writeText: vi.fn(() => Promise.resolve()) }, configurable: true });
  keysA = [key("app-web"), key("batch-nuit", "Pending")];
  api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a" })] });
  api.on("GET /api/v1/tenants/equipe-a/keys", () => ({ keys: keysA }));
});

const table = () => screen.getByRole("table", { name: "Clés API" });
const row = (name: string) => within(table()).getAllByRole("row").find((r) => within(r).queryByText(name, { exact: true })) as HTMLElement;

describe("KeyList", () => {
  it("lists the keys of the tenant with their phase and date, and the read command", async () => {
    render(<KeyList />);
    expect(screen.getByRole("heading", { level: 1, name: "Clés API" })).toBeTruthy();
    await waitFor(() => expect(row("app-web")).toBeTruthy());
    expect(within(table()).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Nom", "Phase", "Créée le", "Action"]);
    expect(within(row("app-web")).getByText("Prête")).toBeTruthy();
    expect(within(row("batch-nuit")).getByText("En attente")).toBeTruthy();
    expect(within(row("app-web")).getByText(formatDateTime("2026-11-02T10:30:00Z"))).toBeTruthy();
    const hint = screen.getAllByRole("region", { name: "Commande équivalente" }).at(-1);
    expect(hint?.textContent).toContain("jazo key list --tenant 'equipe-a'");
  });

  it("offers the tenants of the caller to choose from", async () => {
    me = admin;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "default" }), tenant({ name: "equipe-a" })] });
    api.on("GET /api/v1/tenants/default/keys", { keys: [key("default-admin")] });
    render(<KeyList />);
    const select = (await screen.findByLabelText("Locataire")) as HTMLSelectElement;
    await waitFor(() => expect(Array.from(select.options).map((o) => o.value)).toEqual(["default", "equipe-a"]));
    await waitFor(() => expect(row("default-admin")).toBeTruthy());
    await userEvent.selectOptions(select, "equipe-a");
    await waitFor(() => expect(row("app-web")).toBeTruthy());
    expect(screen.getAllByRole("region", { name: "Commande équivalente" }).at(-1)?.textContent).toContain("jazo key list --tenant 'equipe-a'");
  });

  it("offers no revocation of the installer's key default-admin", async () => {
    me = admin;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "default" })] });
    api.on("GET /api/v1/tenants/default/keys", { keys: [key("default-admin"), key("ci")] });
    render(<KeyList />);
    await waitFor(() => expect(row("default-admin")).toBeTruthy());
    expect(within(row("default-admin")).queryByRole("button")).toBeNull();
    expect(within(row("default-admin")).getByText("clé de l'installeur")).toBeTruthy();
    expect(within(row("ci")).getByRole("button", { name: "Révoquer ci" })).toBeTruthy();
  });

  it("offers no revocation of the key of the chat interface", async () => {
    me = admin;
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "chat" })] });
    api.on("GET /api/v1/tenants/chat/keys", { keys: [key("chat"), key("autre")] });
    render(<KeyList />);
    await waitFor(() => expect(row("chat")).toBeTruthy());
    expect(within(row("chat")).queryByRole("button")).toBeNull();
    expect(within(row("chat")).getByText("clé de l'interface de chat")).toBeTruthy();
    expect(within(row("autre")).getByRole("button", { name: "Révoquer autre" })).toBeTruthy();
  });

  it("gives a viewer the list without any create or revoke button", async () => {
    me = lecteurA;
    render(<KeyList />);
    await waitFor(() => expect(row("app-web")).toBeTruthy());
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Copier"]);
  });

  it("creates a key: the value only in the dialog, gone once closed, the list read again", async () => {
    api.on("POST /api/v1/tenants/equipe-a/keys", (call: { body: { name: string } }) => {
      keysA = [...keysA, key(call.body.name)];
      return { name: call.body.name, value: CANARY, equivalent: { cli: "jazo key create 'ci' --tenant 'equipe-a'" } };
    });
    render(<KeyList />);
    await userEvent.click(await screen.findByRole("button", { name: "Créer une clé" }));
    await userEvent.type(screen.getByLabelText("Nom de la clé"), "ci");
    await userEvent.click(screen.getByRole("button", { name: "Créer la clé" }));
    const dialog = await screen.findByRole("dialog", { name: "Clé « ci » créée" });
    expect(within(dialog).getByText(CANARY)).toBeTruthy();
    await waitFor(() => expect(row("ci")).toBeTruthy());

    await userEvent.click(within(dialog).getByRole("button", { name: "Fermer" }));
    expect(documentHolds(CANARY)).toBe(false);
    expect(screen.getByText("Clé « ci » créée pour « equipe-a ».")).toBeTruthy();
    expect(screen.getAllByRole("region", { name: "Commande équivalente" })[0]?.textContent).toContain("jazo key create 'ci' --tenant 'equipe-a'");
    expect(api.count("POST /api/v1/tenants/equipe-a/keys")).toBe(1);
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Créer une clé" }));
  });

  it("on 504 key_not_issued, shows the message without value and lists the key with its phase", async () => {
    const message = "La clé a été créée, mais sa valeur n'a pas pu être remise dans le délai imparti ; supprimez-la puis créez-la de nouveau.";
    api.on("POST /api/v1/tenants/equipe-a/keys", (call: { body: { name: string } }) => {
      keysA = [...keysA, key(call.body.name, "NotReady")];
      return apiError(504, "key_not_issued", message)();
    });
    render(<KeyList />);
    await userEvent.click(await screen.findByRole("button", { name: "Créer une clé" }));
    await userEvent.type(screen.getByLabelText("Nom de la clé"), "ci");
    await userEvent.click(screen.getByRole("button", { name: "Créer la clé" }));
    expect(await within(screen.getByRole("dialog")).findByText(message)).toBeTruthy();
    await waitFor(() => expect(within(row("ci")).getByText("Non émise")).toBeTruthy());
    expect(within(row("ci")).getByRole("button", { name: "Révoquer ci" })).toBeTruthy();
  });

  it("revokes a key after confirmation, shows the equivalent command and reads the list again", async () => {
    api.on("DELETE /api/v1/tenants/equipe-a/keys/app-web", () => {
      keysA = keysA.filter((k) => k.name !== "app-web");
      return { name: "app-web", equivalent: { cli: "jazo key revoke 'app-web' --tenant 'equipe-a'" } };
    });
    render(<KeyList />);
    await userEvent.click(await screen.findByRole("button", { name: "Révoquer app-web" }));
    const dialog = screen.getByRole("dialog", { name: "Révoquer la clé « app-web »" }) as HTMLDialogElement;
    await userEvent.click(within(dialog).getByRole("button", { name: "Révoquer" }));
    expect(await screen.findByText("Clé « app-web » révoquée.")).toBeTruthy();
    expect(dialog.isConnected).toBe(true);
    expect(dialog.open).toBe(false);
    expect(screen.getAllByRole("region", { name: "Commande équivalente" })[0]?.textContent).toContain("jazo key revoke 'app-web' --tenant 'equipe-a'");
    await waitFor(() => expect(within(table()).queryByText("app-web")).toBeNull());
    expect(api.count("DELETE /api/v1/tenants/equipe-a/keys/app-web")).toBe(1);
  });

  it("shows a refusal of the revocation in the dialog", async () => {
    api.on("DELETE /api/v1/tenants/equipe-a/keys/app-web", apiError(409, "conflict", "Cette clé est gérée par la plateforme : elle ne peut pas être supprimée par l'API."));
    render(<KeyList />);
    await userEvent.click(await screen.findByRole("button", { name: "Révoquer app-web" }));
    const dialog = screen.getByRole("dialog", { name: "Révoquer la clé « app-web »" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Révoquer" }));
    expect(await within(dialog).findByText("Cette clé est gérée par la plateforme : elle ne peut pas être supprimée par l'API.")).toBeTruthy();
  });

  it("says that no key can be issued while the tenant has no allowed model", async () => {
    api.on("GET /api/v1/tenants", { tenants: [tenant({ name: "equipe-a", allowedModels: [] })] });
    render(<KeyList />);
    expect(await screen.findByText(NO_ALLOWED_MODELS)).toBeTruthy();
  });

  it("renders a hostile key name as text, cut", async () => {
    keysA = [key("<img src=x onerror=alert(1)>" + "A".repeat(500))];
    const { container } = render(<KeyList />);
    await waitFor(() => expect(within(table()).getByText(/^<img src=x onerror=alert\(1\)>/)).toBeTruthy());
    expect(container.querySelector("main img, table img")).toBeNull();
    expect((table().textContent ?? "").length).toBeLessThan(300);
  });

  it("shows the error of the tenants and keeps no key list", async () => {
    api.on("GET /api/v1/tenants", apiError(503, "backend_unavailable", "API du cluster indisponible."));
    render(<KeyList />);
    expect(await screen.findByText("API du cluster indisponible.")).toBeTruthy();
    expect(screen.queryByRole("table", { name: "Clés API" })).toBeNull();
  });
});
