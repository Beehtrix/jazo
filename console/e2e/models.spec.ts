// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page } from "@playwright/test";

import { expect, loginAs, resetBackend, test } from "./fixtures";

test.beforeEach(async () => {
  await resetBackend();
});

const catalog = (page: Page) => page.getByRole("table", { name: "Catalogue" });
const shared = (page: Page) => page.getByRole("table", { name: "Modèles partagés" });
const sharedRow = (page: Page, name: string) => shared(page).getByRole("row").filter({ has: page.getByText(name, { exact: true }) });

test("l'administrateur déploie un modèle partagé du catalogue, voit sa phase évoluer et la commande équivalente, puis le retire", async ({ page }) => {
  await loginAs(page, "admin");
  await page.goto("/modeles/");
  await expect(page.getByRole("heading", { level: 1, name: "Modèles" })).toBeVisible();

  // A gated entry is listed, not deployable; the Flux-managed instance has no removal.
  const gated = catalog(page).getByRole("row").filter({ hasText: "llama-3.1-8b-instruct" });
  await expect(gated).toContainText("accès restreint");
  await expect(gated.getByRole("button")).toHaveCount(0);
  await expect(sharedRow(page, "qwen2-5-0-5b")).toContainText("géré par la plateforme");
  await expect(sharedRow(page, "qwen2-5-0-5b").getByRole("button")).toHaveCount(0);

  await catalog(page).getByRole("button", { name: "Déployer qwen2.5-7b-instruct-awq" }).click();
  const dialog = page.getByRole("dialog", { name: "Déployer qwen2.5-7b-instruct-awq" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Nom de l'instance")).toHaveValue("qwen2-5-7b-instruct-awq");
  await expect(dialog.getByLabel("Nom de l'instance")).toBeFocused();
  // Fraction and count are exclusive: refused before any call.
  await dialog.getByLabel("Fraction de GPU").fill("0.5");
  await dialog.getByLabel("Nombre de GPU").fill("1");
  await dialog.getByRole("button", { name: "Déployer" }).click();
  await expect(dialog.getByText("La fraction et le nombre de GPU sont exclusifs : n'indiquez que l'un des deux.")).toBeVisible();
  await dialog.getByLabel("Nombre de GPU").fill("");
  await dialog.getByLabel("Répliques maximales").fill("2");
  await dialog.getByRole("button", { name: "Déployer" }).click();
  await expect(dialog).toBeHidden();

  const main = page.getByRole("main");
  await expect(main.getByRole("status").filter({ hasText: "Déploiement de « qwen2-5-7b-instruct-awq » demandé : le modèle démarre." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(
    "jazo model deploy 'qwen2.5-7b-instruct-awq' --name 'qwen2-5-7b-instruct-awq' --shared --gpu-fraction '0.5' --min '1' --max '2'",
  );
  const row = sharedRow(page, "qwen2-5-7b-instruct-awq");
  await expect(row).toContainText("En attente");
  await expect(row).toContainText("0 / 1 (jusqu'à 2)");
  await expect(row).toContainText("0,5 GPU");
  // The dev server starts it 2 s after; the screen reads again every 5 s.
  await expect(row).toContainText("En service", { timeout: 15_000 });
  await expect(row).toContainText("1 / 1 (jusqu'à 2)");

  await row.getByRole("button", { name: "Retirer qwen2-5-7b-instruct-awq" }).click();
  const confirm = page.getByRole("dialog", { name: "Retirer le modèle « qwen2-5-7b-instruct-awq »" });
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "Retirer" }).click();
  await expect(confirm).toBeHidden();
  await expect(main.getByRole("status").filter({ hasText: "Retrait du modèle « qwen2-5-7b-instruct-awq » demandé." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText("jazo model delete 'qwen2-5-7b-instruct-awq' --shared");
  await expect(main.getByText("Retiré des modèles autorisés : qwen2.5-7b-instruct-awq.")).toBeVisible();
  await expect(sharedRow(page, "qwen2-5-7b-instruct-awq")).toHaveCount(0);
});

for (const persona of ["chef-a", "lecteur-a"] as const) {
  test(`${persona} lit le catalogue et les modèles sans aucun bouton de déploiement ni de retrait`, async ({ page }) => {
    await loginAs(page, persona);
    await page.goto("/modeles/");
    await expect(catalog(page).getByText("qwen2.5-7b-instruct-awq")).toBeVisible();
    await expect(sharedRow(page, "mistral-7b")).toContainText("En attente");
    const dedicated = page.getByRole("table", { name: "Modèles dédiés" });
    await expect(dedicated).toContainText("equipe-a/qwen2.5-0.5b-instruct");
    await expect(page.getByLabel("Locataire")).toHaveValue("equipe-a");
    await expect(page.getByRole("main").getByRole("button")).toHaveText(["Copier"]);
    await expect(page.getByRole("main").getByRole("region", { name: "Commande équivalente" })).toContainText("jazo model list");
  });
}
