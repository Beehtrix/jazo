// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// The six Grafana views of the platform (spec §5.7), by the uid of their file
// in platform-core/components/monitoring/dashboards (test/policy checks both
// lists: TestConsoleDashboards_uidsExist). Write each one on the form
// { uid: "...", title: "..." }: the policy test reads this file as text.
export type View = { uid: string; title: string };

export const views: View[] = [
  { uid: "jazo-platform-health", title: "Santé plateforme" },
  { uid: "jazo-gpu-capacity", title: "Capacité GPU" },
  { uid: "jazo-usage", title: "Usage métier" },
  { uid: "jazo-costs", title: "Coûts (FinOps)" },
  { uid: "jazo-models", title: "Modèles" },
  { uid: "jazo-compliance-audit", title: "Conformité et audit" },
];

// grafanaPageUrl is the page of the view in Grafana (grafanaUrl of
// /console-config.json, with or without its final slash).
export function grafanaPageUrl(grafanaUrl: string, uid: string): string {
  return `${grafanaUrl.replace(/\/+$/, "")}/d/${encodeURIComponent(uid)}`;
}

// frameUrl is the same page in kiosk mode (no menu nor top bar of Grafana),
// for the frame of the console.
export function frameUrl(grafanaUrl: string, uid: string): string {
  return `${grafanaPageUrl(grafanaUrl, uid)}?kiosk`;
}
