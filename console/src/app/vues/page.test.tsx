// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Me } from "@/api/client";
import { admin, chefA, lecteurA } from "@/test-utils/fakeApi";

import ViewsPage from "./page";

let me: Me = admin;
vi.mock("@/auth/AuthProvider", () => ({
  useAuth: () => ({
    status: "authenticated",
    me,
    config: { issuer: "https://auth.lab.example:8443/realms/jazo", clientId: "jazo-console", grafanaUrl: "https://grafana.lab.example:8443/", version: "test" },
    signOut: () => undefined,
    retry: () => undefined,
  }),
}));

beforeEach(() => {
  me = admin;
});

describe("ViewsPage", () => {
  it("frames the views of Grafana for the platform administrator", () => {
    render(<ViewsPage />);
    expect(screen.getByRole("heading", { level: 1, name: "Vues Grafana" })).toBeTruthy();
    expect(screen.getByTitle("Vue Grafana : Santé plateforme").getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-platform-health?kiosk");
  });

  it.each([
    ["a tenant administrator", chefA],
    ["a viewer", lecteurA],
  ])("is « Introuvable » for %s, without any frame", (_, who) => {
    me = who;
    const { container } = render(<ViewsPage />);
    expect(screen.getByRole("heading", { level: 1, name: "Introuvable" })).toBeTruthy();
    expect(container.querySelector("iframe")).toBeNull();
    expect(screen.queryByRole("link", { name: /Grafana/ })).toBeNull();
  });
});
