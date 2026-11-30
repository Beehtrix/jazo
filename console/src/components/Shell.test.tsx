// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import type { Auth } from "@/auth/AuthProvider";

import { Shell } from "./Shell";

let auth: Auth;
vi.mock("@/auth/AuthProvider", () => ({ useAuth: () => auth }));
vi.mock("next/navigation", () => ({ usePathname: () => "/" }));

const config = { issuer: "https://auth.test/realms/jazo", clientId: "jazo-console", grafanaUrl: "https://grafana.test/", version: "1.2.3" };
const me = (over: Partial<Me>): Me => ({ subject: "s", username: "u", platformAdmin: false, tenants: [], ...over });

function signedIn(m: Me): Auth {
  return { status: "authenticated", me: m, config, signOut: vi.fn(), retry: vi.fn() };
}

function navLabels(): string[] {
  return screen.queryAllByRole("link").map((l) => l.textContent ?? "");
}

beforeEach(() => {
  auth = { status: "loading", signOut: vi.fn(), retry: vi.fn() };
});

describe("Shell", () => {
  it("renders no screen while signing in", () => {
    render(<Shell>écran</Shell>);
    expect(screen.getByRole("status").textContent).toBe("Connexion en cours…");
    expect(screen.queryByText("écran")).toBeNull();
  });

  it("shows the error with « Réessayer »", () => {
    auth = { status: "error", message: "La connexion a été refusée.", signOut: vi.fn(), retry: vi.fn() };
    render(<Shell>écran</Shell>);
    expect(screen.getByRole("alert").textContent).toBe("La connexion a été refusée.");
    screen.getByRole("button", { name: "Réessayer" }).click();
    expect(auth.retry).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("écran")).toBeNull();
  });

  it("shows « Aucun droit sur cette console » without rendering the screen", () => {
    auth = signedIn(me({ username: "sans-role" }));
    render(<Shell>écran</Shell>);
    expect(screen.getByRole("heading", { name: "Aucun droit sur cette console" })).toBeTruthy();
    expect(screen.queryByText("écran")).toBeNull();
    expect(screen.queryByRole("navigation")).toBeNull();
    expect(screen.getByRole("button", { name: "Se déconnecter" })).toBeTruthy();
  });

  it.each([
    ["the platform administrator", me({ platformAdmin: true }), ["Vue d'ensemble", "Locataires", "Modèles", "Clés API", "Journal d'audit", "Vues Grafana"]],
    ["a tenant-admin", me({ tenants: [{ name: "equipe-a", role: "tenant-admin" }] }), ["Vue d'ensemble", "Locataires", "Modèles", "Clés API", "Journal d'audit"]],
    ["a viewer", me({ tenants: [{ name: "equipe-a", role: "viewer" }] }), ["Vue d'ensemble", "Locataires", "Modèles", "Clés API"]],
  ])("gives %s its menus, its name, « Se déconnecter » and the version", (_who, m, labels) => {
    auth = signedIn({ ...m, username: "<b>nom</b>" });
    render(<Shell>écran</Shell>);
    expect(navLabels()).toEqual(labels);
    expect(screen.getByText("écran")).toBeTruthy();
    expect(screen.getByText("<b>nom</b>")).toBeTruthy();
    expect(screen.getByText("Plateforme JAZO, version 1.2.3")).toBeTruthy();
    screen.getByRole("button", { name: "Se déconnecter" }).click();
    expect(auth.signOut).toHaveBeenCalledTimes(1);
  });
});
