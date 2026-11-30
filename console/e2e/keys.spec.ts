// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { BrowserContext, Page } from "@playwright/test";

import { CONSOLE_ORIGIN, expect, loginAs, resetBackend, test } from "./fixtures";

test.beforeEach(async () => {
  await resetBackend();
});

const KEYS = `${CONSOLE_ORIGIN}/api/v1/tenants/equipe-a/keys`;
const table = (page: Page) => page.getByRole("table", { name: "Clés API" });
const keyRow = (page: Page, name: string) => table(page).getByRole("row").filter({ has: page.getByText(name, { exact: true }) });

// storedValues: every name and value of localStorage and sessionStorage, read
// as a page script would (a string: the rules of the console code forbid
// naming these storages).
async function storedValues(page: Page, context: BrowserContext): Promise<string[]> {
  const local = (await context.storageState()).origins.flatMap((o) => o.localStorage.flatMap((e) => [e.name, e.value]));
  const pageLocal = (await page.evaluate("Object.entries(window.localStorage).flat()")) as string[];
  const session = (await page.evaluate("Object.entries(window.sessionStorage).flat()")) as string[];
  return [...local, ...pageLocal, ...session];
}

test("chef-a crée une clé pour equipe-a, copie sa valeur, ferme, et la valeur n'est plus nulle part ; il la révoque", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: CONSOLE_ORIGIN });
  const messages: string[] = [];
  page.on("console", (m) => messages.push(m.text()));
  page.on("pageerror", (e) => messages.push(e.message));
  await loginAs(page, "chef-a");
  await page.goto("/cles/");
  await expect(page.getByLabel("Locataire")).toHaveValue("equipe-a");
  await expect(keyRow(page, "app-web")).toContainText("Prête");

  await page.getByRole("button", { name: "Créer une clé" }).click();
  const dialog = page.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »" });
  await expect(dialog.getByLabel("Nom de la clé")).toBeFocused();
  await dialog.getByLabel("Nom de la clé").fill("ci-apikey");
  await dialog.getByRole("button", { name: "Créer la clé" }).click();
  await expect(dialog.getByText("Le nom de la clé ne peut pas se terminer par « -apikey » : ce suffixe est réservé.")).toBeVisible();
  await dialog.getByLabel("Nom de la clé").fill("ci");
  const answer = page.waitForResponse((r) => r.url() === KEYS && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "Créer la clé" }).click();
  const canary = ((await (await answer).json()) as { value: string }).value;
  expect(canary).toMatch(/^sk-dev-[0-9a-f]{32}$/);

  const shown = page.getByRole("dialog", { name: "Clé « ci » créée" });
  await expect(shown.getByRole("region", { name: "Valeur de la clé" }).locator("code")).toHaveText(canary);
  await expect(shown).toContainText("Cette valeur ne sera plus affichée.");
  await shown.getByRole("button", { name: "Copier la valeur" }).click();
  await expect(shown.getByRole("status")).toHaveText("Valeur copiée.");
  expect(await page.evaluate("navigator.clipboard.readText()")).toBe(canary);
  await shown.getByRole("button", { name: "Fermer" }).click();
  await expect(shown).toBeHidden();

  const main = page.getByRole("main");
  await expect(main.getByRole("status").filter({ hasText: "Clé « ci » créée pour « equipe-a »." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText("jazo key create 'ci' --tenant 'equipe-a'");
  await expect(keyRow(page, "ci")).toContainText("Prête");
  await page.waitForLoadState("networkidle");
  // Nowhere once closed: the document, the storages, the address, the console.
  expect(await page.content()).not.toContain(canary);
  for (const v of await storedValues(page, context)) {
    expect(v).not.toContain(canary);
  }
  expect(page.url()).not.toContain(canary);
  expect(messages.filter((m) => m.includes(canary))).toEqual([]);

  await keyRow(page, "ci").getByRole("button", { name: "Révoquer ci" }).click();
  const revoke = page.getByRole("dialog", { name: "Révoquer la clé « ci »" });
  await revoke.getByRole("button", { name: "Révoquer" }).click();
  await expect(main.getByRole("status").filter({ hasText: "Clé « ci » révoquée." })).toBeVisible();
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText("jazo key revoke 'ci' --tenant 'equipe-a'");
  await expect(keyRow(page, "ci")).toHaveCount(0);
  expect(await page.content()).not.toContain(canary);

  // No deployment for a team administrator.
  await page.getByRole("navigation", { name: "Navigation principale" }).getByRole("link", { name: "Modèles" }).click();
  await expect(page.getByRole("table", { name: "Catalogue" }).getByText("qwen2.5-7b-instruct-awq")).toBeVisible();
  await expect(page.getByRole("button", { name: /^Déployer/ })).toHaveCount(0);
});

test("504 key_not_issued : message sans valeur, la clé reste listée avec sa phase", async ({ page }) => {
  await loginAs(page, "chef-a");
  await page.goto("/cles/");
  await page.getByRole("button", { name: "Créer une clé" }).click();
  const dialog = page.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »" });
  await dialog.getByLabel("Nom de la clé").fill("sans-valeur-1");
  const answer = page.waitForResponse((r) => r.url() === KEYS && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "Créer la clé" }).click();
  expect((await answer).status()).toBe(504);
  await expect(dialog.getByRole("alert")).toHaveText(
    "La clé a été créée, mais sa valeur n'a pas pu être remise dans le délai imparti ; supprimez-la puis créez-la de nouveau.",
  );
  await expect(dialog.getByRole("region", { name: "Valeur de la clé" })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Fermer" }).click();
  await expect(keyRow(page, "sans-valeur-1")).toContainText("Non émise");
  await expect(keyRow(page, "sans-valeur-1").getByRole("button", { name: "Révoquer sans-valeur-1" })).toBeVisible();
});

test("une création lente : bouton désactivé, un seul POST malgré le double clic", async ({ page }) => {
  await loginAs(page, "chef-a");
  await page.goto("/cles/");
  const posts: string[] = [];
  page.on("request", (r) => {
    if (r.url() === KEYS && r.method() === "POST") {
      posts.push(r.url());
    }
  });
  await page.getByRole("button", { name: "Créer une clé" }).click();
  const dialog = page.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »" });
  await dialog.getByLabel("Nom de la clé").fill("lente-1");
  const create = dialog.getByRole("button", { name: "Créer la clé" });
  await create.dblclick();
  await expect(create).toBeDisabled();
  await expect(page.getByRole("dialog", { name: "Clé « lente-1 » créée" })).toBeVisible({ timeout: 10_000 });
  expect(posts).toHaveLength(1);
  await page.getByRole("button", { name: "Fermer" }).click();
  await expect(keyRow(page, "lente-1")).toHaveCount(1);
});

test("Échap deux fois pendant une création lente : la boîte reste ouverte, la valeur s'y affiche, puis disparaît à la fermeture", async ({ page, context }) => {
  await loginAs(page, "chef-a");
  await page.goto("/cles/");
  await page.getByRole("button", { name: "Créer une clé" }).click();
  const dialog = page.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »" });
  await dialog.getByLabel("Nom de la clé").fill("lente-2");
  const answer = page.waitForResponse((r) => r.url() === KEYS && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "Créer la clé" }).click();
  // The first Escape uses up the user activation; Chromium closes the
  // dialog on the second, without letting the page prevent it.
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  const canary = ((await (await answer).json()) as { value: string }).value;
  const shown = page.getByRole("dialog", { name: "Clé « lente-2 » créée" });
  await expect(shown).toBeVisible();
  await expect(shown.getByRole("region", { name: "Valeur de la clé" }).locator("code")).toHaveText(canary);
  expect(await page.evaluate("document.querySelector('dialog[open] code')?.textContent")).toBe(canary);
  await shown.getByRole("button", { name: "Fermer" }).click();
  await expect(shown).toBeHidden();
  expect(await page.content()).not.toContain(canary);
  for (const v of await storedValues(page, context)) {
    expect(v).not.toContain(canary);
  }
  // Not stuck: the dialog opens again.
  await page.getByRole("button", { name: "Créer une clé" }).click();
  await expect(page.getByRole("dialog", { name: "Nouvelle clé pour « equipe-a »" })).toBeVisible();
});

test("lecteur-a liste les clés de equipe-a sans pouvoir en créer ni en révoquer", async ({ page }) => {
  await loginAs(page, "lecteur-a");
  await page.goto("/cles/");
  await expect(keyRow(page, "app-web")).toContainText("Prête");
  await expect(keyRow(page, "batch-nuit")).toContainText("En attente");
  await expect(page.getByRole("main").getByRole("button")).toHaveText(["Copier"]);
  await expect(page.getByRole("main").getByRole("region", { name: "Commande équivalente" })).toContainText("jazo key list --tenant 'equipe-a'");
});

test("l'administrateur ne peut révoquer ni default-admin, la clé de l'installeur, ni celle de l'interface de chat", async ({ page }) => {
  await loginAs(page, "admin");
  await page.goto("/cles/");
  await page.getByLabel("Locataire").selectOption("default");
  await expect(keyRow(page, "default-admin")).toContainText("clé de l'installeur");
  await expect(keyRow(page, "default-admin").getByRole("button")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Créer une clé" })).toBeVisible();
  await page.getByLabel("Locataire").selectOption("chat");
  await expect(keyRow(page, "chat")).toContainText("clé de l'interface de chat");
  await expect(keyRow(page, "chat").getByRole("button")).toHaveCount(0);
});
