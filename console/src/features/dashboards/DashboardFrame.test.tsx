// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { DashboardFrame } from "./DashboardFrame";

const GRAFANA = "https://grafana.lab.example:8443/";

const frame = () => screen.getByTitle(/^Vue Grafana/) as HTMLIFrameElement;

describe("DashboardFrame", () => {
  it("offers the six views as tabs, the first one framed", () => {
    render(<DashboardFrame grafanaUrl={GRAFANA} />);
    const tabs = within(screen.getByRole("tablist", { name: "Vues Grafana" })).getAllByRole("tab");
    expect(tabs.map((t) => t.textContent)).toEqual(["Santé plateforme", "Capacité GPU", "Usage métier", "Coûts (FinOps)", "Modèles", "Conformité et audit"]);
    expect(tabs.map((t) => t.getAttribute("aria-selected"))).toEqual(["true", "false", "false", "false", "false", "false"]);
    const panel = screen.getByRole("tabpanel", { name: "Santé plateforme" });
    expect(within(panel).getByTitle("Vue Grafana : Santé plateforme")).toBe(frame());
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-platform-health?kiosk");
    expect(frame().getAttribute("referrerpolicy")).toBe("no-referrer");
  });

  it("always offers « Ouvrir dans Grafana », in a new tab", () => {
    render(<DashboardFrame grafanaUrl={GRAFANA} />);
    const link = screen.getByRole("link", { name: /Ouvrir dans Grafana/ });
    expect(link.getAttribute("href")).toBe("https://grafana.lab.example:8443/d/jazo-platform-health");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it("frames the view of the tab chosen, by click or arrow keys", async () => {
    render(<DashboardFrame grafanaUrl={GRAFANA} />);
    await userEvent.click(screen.getByRole("tab", { name: "Coûts (FinOps)" }));
    expect(screen.getByRole("tab", { name: "Coûts (FinOps)" }).getAttribute("aria-selected")).toBe("true");
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-costs?kiosk");
    expect(frame().title).toBe("Vue Grafana : Coûts (FinOps)");
    expect(screen.getByRole("link", { name: /Ouvrir dans Grafana/ }).getAttribute("href")).toBe("https://grafana.lab.example:8443/d/jazo-costs");

    await userEvent.keyboard("{ArrowRight}");
    expect(document.activeElement).toBe(screen.getByRole("tab", { name: "Modèles" }));
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-models?kiosk");
    await userEvent.keyboard("{End}");
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-compliance-audit?kiosk");
    await userEvent.keyboard("{ArrowRight}");
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-platform-health?kiosk");
    await userEvent.keyboard("{ArrowLeft}");
    expect(frame().getAttribute("src")).toBe("https://grafana.lab.example:8443/d/jazo-compliance-audit?kiosk");
    await userEvent.keyboard("{Home}");
    expect(document.activeElement).toBe(screen.getByRole("tab", { name: "Santé plateforme" }));
    // One tab in the tab order: the selected one.
    expect(screen.getAllByRole("tab").map((t) => t.tabIndex)).toEqual([0, -1, -1, -1, -1, -1]);
  });
});
