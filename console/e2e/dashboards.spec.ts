// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page } from "@playwright/test";

import { CONSOLE_ORIGIN, expect, ISSUER_ORIGIN, loginAs, resetBackend, test } from "./fixtures";

test.beforeEach(async () => {
  await resetBackend();
});

const VIEWS = ["Santé plateforme", "Capacité GPU", "Usage métier", "Coûts (FinOps)", "Modèles", "Conformité et audit"];
const nav = (page: Page) => page.getByRole("navigation", { name: "Navigation principale" });

test("l'administrateur voit les six vues dans un cadre servi par l'hôte de Grafana, et le lien de repli", async ({ page }) => {
  await loginAs(page, "admin");
  await nav(page).getByRole("link", { name: "Vues Grafana" }).click();
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { level: 1, name: "Vues Grafana" })).toBeVisible();
  await expect(main.getByRole("tablist", { name: "Vues Grafana" }).getByRole("tab")).toHaveText(VIEWS);

  const frame = main.locator("iframe");
  await expect(frame).toHaveAttribute("title", "Vue Grafana : Santé plateforme");
  await expect(frame).toHaveAttribute("src", `${ISSUER_ORIGIN}/grafana/d/jazo-platform-health?kiosk`);
  // The page of the second origin is shown in the frame (its frame-ancestors
  // names the console origin).
  await expect(page.frameLocator("iframe").getByRole("heading", { level: 1, name: "Santé plateforme" })).toBeVisible();
  await expect(main.getByRole("link", { name: "Ouvrir dans Grafana" })).toHaveAttribute("href", `${ISSUER_ORIGIN}/grafana/d/jazo-platform-health`);

  await main.getByRole("tab", { name: "Coûts (FinOps)" }).click();
  await expect(main.getByRole("tab", { name: "Coûts (FinOps)" })).toHaveAttribute("aria-selected", "true");
  await expect(page.frameLocator("iframe").getByRole("heading", { level: 1, name: "Coûts (FinOps)" })).toBeVisible();
  await expect(main.getByRole("link", { name: "Ouvrir dans Grafana" })).toHaveAttribute("href", `${ISSUER_ORIGIN}/grafana/d/jazo-costs`);
  await page.keyboard.press("ArrowRight");
  await expect(main.getByRole("tab", { name: "Modèles" })).toBeFocused();
  await expect(page.frameLocator("iframe").getByRole("heading", { level: 1, name: "Modèles" })).toBeVisible();
});

test("chef-a n'a pas d'écran « Vues Grafana » : absent du menu, « Introuvable » à son adresse, aucun appel à Grafana", async ({ page }) => {
  const grafana: string[] = [];
  page.on("request", (r) => {
    if (r.url().includes("/grafana/")) {
      grafana.push(r.url());
    }
  });
  await loginAs(page, "chef-a");
  await expect(nav(page).getByRole("link", { name: "Vues Grafana" })).toHaveCount(0);
  await page.goto("/vues/");
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { level: 1, name: "Introuvable" })).toBeVisible();
  await expect(main.locator("iframe")).toHaveCount(0);
  await expect(main.getByRole("link", { name: "Ouvrir dans Grafana" })).toHaveCount(0);
  await page.waitForLoadState("networkidle");
  expect(grafana).toEqual([]);
});

test("un parcours complet des six écrans ne contacte que la console et l'émetteur", async ({ page, context }) => {
  const origins = new Set<string>();
  context.on("request", (r) => {
    const u = new URL(r.url());
    if (u.protocol !== "data:" && u.protocol !== "blob:") {
      origins.add(u.origin);
    }
  });
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await loginAs(page, "admin");
  const main = page.getByRole("main");
  const screens: [string, () => Promise<void>][] = [
    ["Vue d'ensemble", () => expect(main.getByRole("region", { name: "Coût horaire" })).toBeVisible()],
    ["Locataires", () => expect(main.getByRole("table", { name: "Locataires" })).toBeVisible()],
    ["Modèles", () => expect(main.getByRole("heading", { level: 1, name: "Modèles" })).toBeVisible()],
    ["Clés API", () => expect(main.getByRole("table", { name: "Clés API" })).toBeVisible()],
    ["Journal d'audit", () => expect(main.getByRole("table", { name: "Journal d'audit" })).toBeVisible()],
    ["Vues Grafana", () => expect(page.frameLocator("iframe").getByRole("heading", { level: 1, name: "Santé plateforme" })).toBeVisible()],
  ];
  for (const [link, shown] of screens) {
    await nav(page).getByRole("link", { name: link, exact: true }).click();
    await shown();
  }
  for (const view of VIEWS) {
    await main.getByRole("tab", { name: view }).click();
    await expect(page.frameLocator("iframe").getByRole("heading", { level: 1, name: view })).toBeVisible();
  }
  await page.waitForLoadState("networkidle");
  expect([...origins].sort()).toEqual([CONSOLE_ORIGIN, ISSUER_ORIGIN].sort());
  expect(errors).toEqual([]);
});
