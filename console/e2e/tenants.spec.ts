// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page } from "@playwright/test";

import { expect, loginAs, resetBackend, test } from "./fixtures";
import { HOSTILE_PREFIX, HOSTILE_TENANT, injectedElements, watchDialogs } from "./hostile";

test.beforeEach(async () => {
  await resetBackend();
});

const table = (page: Page) => page.getByRole("table", { name: "Locataires" });

test("l'administrateur crée equipe-c, la retrouve, modifie son quota, voit la commande équivalente et la supprime", async ({ page }) => {
  await loginAs(page, "admin");
  await page.goto("/locataires/");
  await expect(page.getByRole("heading", { level: 1, name: "Locataires" })).toBeVisible();
  await expect(table(page).getByRole("link", { name: "equipe-a" })).toBeVisible();

  // Creation, with a quota.
  await page.getByRole("button", { name: "Créer un locataire" }).click();
  await page.getByLabel("Nom", { exact: true }).fill("equipe-c");
  await page.getByLabel("Nom affiché").fill("Équipe C");
  await page.getByLabel("Quota de jetons par mois").fill("1000000");
  await page.getByLabel("Modèles autorisés").fill("chat-default");
  await page.getByRole("button", { name: "Créer le locataire" }).click();
  const main = page.getByRole("main");
  await expect(main.getByRole("status").filter({ hasText: "Locataire « equipe-c » créé." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(
    "jazo tenant create 'equipe-c' --display-name 'Équipe C' --token-quota '1000000' --models 'chat-default'",
  );
  const row = table(page).getByRole("row").filter({ has: page.getByRole("link", { name: "equipe-c" }) });
  await expect(row).toContainText("1 000 000");

  // Modification of the quota.
  await row.getByRole("link", { name: "equipe-c" }).click();
  await expect(page).toHaveURL(/\/locataires\/detail\/\?nom=equipe-c$/);
  await expect(page.getByRole("heading", { level: 1, name: "equipe-c" })).toBeVisible();
  await page.getByRole("button", { name: "Modifier" }).click();
  await page.getByLabel("Quota de jetons par mois").fill("2500000");
  await page.getByRole("button", { name: "Enregistrer" }).click();
  await expect(main.getByRole("status").filter({ hasText: "Locataire « equipe-c » modifié." })).toBeVisible();
  await expect(main.getByText("La CLI n'a pas de commande équivalente pour cette modification.")).toBeVisible();
  await expect(main.getByText("2 500 000")).toBeVisible();

  // Deletion, the name typed again.
  await page.getByRole("button", { name: "Supprimer", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Supprimer le locataire « equipe-c »" });
  await expect(dialog).toBeVisible();
  const confirm = dialog.getByRole("button", { name: "Supprimer définitivement" });
  await dialog.getByLabel("Tapez « equipe-c » pour confirmer").fill("equipe-");
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel("Tapez « equipe-c » pour confirmer").fill("equipe-c");
  await expect(confirm).toBeEnabled();
  await confirm.click();
  await expect(main.getByRole("status").filter({ hasText: "Suppression du locataire « equipe-c » demandée." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText("jazo tenant delete 'equipe-c' --yes");

  await page.getByRole("link", { name: "Retour aux locataires" }).click();
  await expect(table(page).getByRole("link", { name: "equipe-a" })).toBeVisible();
  await expect(table(page).getByRole("link", { name: "equipe-c" })).toHaveCount(0);
});

test("l'administrateur ne voit pas « Supprimer » pour default et chat", async ({ page }) => {
  await loginAs(page, "admin");
  for (const name of ["default", "chat"]) {
    await page.goto(`/locataires/detail/?nom=${name}`);
    await expect(page.getByRole("heading", { level: 1, name })).toBeVisible();
    await expect(page.getByRole("button", { name: "Modifier" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Supprimer", exact: true })).toHaveCount(0);
  }
});

test("chef-a ne voit que equipe-a, sans bouton d'écriture, et equipe-b est « Introuvable »", async ({ page }) => {
  await loginAs(page, "chef-a");
  await page.goto("/locataires/");
  await expect(table(page).getByRole("link", { name: "equipe-a" })).toBeVisible();
  await expect(table(page).getByRole("link")).toHaveCount(1);
  const main = page.getByRole("main");
  await expect(main.getByRole("button")).toHaveText(["Copier"]);

  await page.goto("/locataires/detail/?nom=equipe-a");
  await expect(page.getByRole("heading", { level: 1, name: "equipe-a" })).toBeVisible();
  await expect(main.getByText("Équipe A")).toBeVisible();
  await expect(main.getByRole("button")).toHaveText(["Copier"]);

  await page.goto("/locataires/detail/?nom=equipe-b");
  await expect(page.getByRole("heading", { level: 1, name: "Introuvable" })).toBeVisible();
  await expect(main).not.toContainText("equipe-b");
  await expect(main).not.toContainText("Équipe B");
});

test("lecteur-a lit ses locataires sans aucun bouton d'écriture", async ({ page }) => {
  await loginAs(page, "lecteur-a");
  await page.goto("/locataires/");
  await expect(table(page).getByRole("link", { name: "equipe-a" })).toBeVisible();
  await expect(table(page).getByRole("link")).toHaveCount(1);
  const main = page.getByRole("main");
  await expect(main.getByRole("button")).toHaveText(["Copier"]);
  await main.getByRole("link", { name: "equipe-a" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "equipe-a" })).toBeVisible();
  await expect(main.getByText("2 000 000")).toBeVisible();
  await expect(main.getByRole("button")).toHaveText(["Copier"]);
});

test("un nom affiché hostile est rendu comme du texte, sans boîte d'alerte", async ({ page }) => {
  const dialogs = watchDialogs(page);
  await loginAs(page, "admin");
  await page.goto("/locataires/");
  const row = table(page).getByRole("row").filter({ has: page.getByRole("link", { name: HOSTILE_TENANT }) });
  await expect(row).toContainText(HOSTILE_PREFIX);
  // Truncate: 80 characters and « … », the 10 000 « A » are not all shown.
  expect((await row.textContent())?.length ?? 0).toBeLessThan(400);
  expect(await injectedElements(page)).toBe(0);

  await row.getByRole("link", { name: HOSTILE_TENANT }).click();
  await expect(page.getByRole("heading", { level: 1, name: HOSTILE_TENANT })).toBeVisible();
  await expect(page.getByRole("main")).toContainText(HOSTILE_PREFIX);
  expect(await injectedElements(page)).toBe(0);
  await page.waitForLoadState("networkidle");
  expect(dialogs).toEqual([]);
});
