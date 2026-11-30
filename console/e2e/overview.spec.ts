// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { expect, failBackend, loginAs, resetBackend, test } from "./fixtures";
import { HOSTILE_SCRIPT, injectedElements, watchDialogs } from "./hostile";

test.beforeEach(async () => {
  await resetBackend();
});

test("l'administrateur voit les chiffres de la plateforme et la consommation des locataires", async ({ page }) => {
  const dialogs = watchDialogs(page);
  await loginAs(page, "admin");
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { level: 1, name: "Vue d'ensemble" })).toBeVisible();
  await expect(main.getByRole("region", { name: "Coût horaire" })).toContainText("€");
  await expect(main.getByRole("region", { name: "GPU alloués" })).toBeVisible();
  await expect(main.getByRole("region", { name: "Jetons par heure" })).toBeVisible();
  await expect(main.getByRole("region", { name: "Part non attribuée" })).toContainText("GPU");
  await expect(main.getByRole("region", { name: "Modèles par phase" })).toContainText("En service : 2");
  await expect(main.getByRole("region", { name: "Modèles par phase" })).toContainText("En attente : 1");

  const table = main.getByRole("table", { name: "Consommation des locataires" });
  await expect(table.getByLabel("Part du quota de jetons du locataire equipe-a")).toHaveAttribute("value", "37");
  // Cut at 60 characters in this table.
  await expect(table).toContainText(HOSTILE_SCRIPT);
  await expect(main.getByRole("region", { name: "Commande équivalente" })).toContainText("jazo status");
  await expect(main.getByRole("alert")).toHaveCount(0);
  expect(await injectedElements(page)).toBe(0);
  expect(dialogs).toEqual([]);
});

test("chef-a voit une carte pour equipe-a seulement", async ({ page }) => {
  await loginAs(page, "chef-a");
  const main = page.getByRole("main");
  const card = main.getByRole("region", { name: "equipe-a" });
  await expect(card).toContainText("Coût horaire");
  await expect(card).toContainText("734 902");
  await expect(main.getByRole("region", { name: "equipe-b" })).toHaveCount(0);
  await expect(main.getByRole("table", { name: "Consommation des locataires" })).toHaveCount(0);
  await expect(main.getByRole("button")).toHaveText(["Actualiser", "Copier"]);
});

test("Prometheus arrêté : bandeau sur la vue d'ensemble, écran des locataires intact", async ({ page }) => {
  await failBackend("prometheus");
  await loginAs(page, "admin");
  const main = page.getByRole("main");
  await expect(main.getByRole("alert")).toContainText("Les métriques sont momentanément injoignables");
  await expect(main.getByRole("region", { name: "Coût horaire" })).toHaveCount(0);
  const table = main.getByRole("table", { name: "Consommation des locataires" });
  await expect(table).toContainText("equipe-a");

  await page.getByRole("navigation", { name: "Navigation principale" }).getByRole("link", { name: "Locataires" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Locataires" })).toBeVisible();
  await expect(main.getByRole("table", { name: "Locataires" }).getByRole("link", { name: "equipe-a" })).toBeVisible();
  await expect(main.getByRole("alert")).toHaveCount(0);
});
