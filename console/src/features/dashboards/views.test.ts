// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { frameUrl, grafanaPageUrl, views } from "./views";

describe("views", () => {
  it("are the six views of the platform, by uid", () => {
    expect(views.map((v) => v.uid)).toEqual([
      "jazo-platform-health",
      "jazo-gpu-capacity",
      "jazo-usage",
      "jazo-costs",
      "jazo-models",
      "jazo-compliance-audit",
    ]);
    expect(views.map((v) => v.title)).toEqual(["Santé plateforme", "Capacité GPU", "Usage métier", "Coûts (FinOps)", "Modèles", "Conformité et audit"]);
  });

  it("frame <grafanaUrl>/d/<uid>?kiosk, with or without a final slash", () => {
    expect(frameUrl("https://grafana.lab.example:8443/", "jazo-costs")).toBe("https://grafana.lab.example:8443/d/jazo-costs?kiosk");
    expect(frameUrl("https://grafana.lab.example", "jazo-costs")).toBe("https://grafana.lab.example/d/jazo-costs?kiosk");
    expect(frameUrl("https://127.0.0.1:8788/grafana/", "jazo-usage")).toBe("https://127.0.0.1:8788/grafana/d/jazo-usage?kiosk");
  });

  it("open the full page of Grafana without kiosk", () => {
    expect(grafanaPageUrl("https://grafana.lab.example:8443/", "jazo-costs")).toBe("https://grafana.lab.example:8443/d/jazo-costs");
  });
});
