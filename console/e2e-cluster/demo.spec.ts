// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page } from "@playwright/test";

import { completion, expect, signIn, test } from "./fixtures";

// The demonstration journey of the console (D44) on the cluster of make e2e,
// in Chromium: Keycloak, Grafana and the gateway are the real ones. The
// platform administrator runs the four steps (team, model, key, usage and
// audit), opens the views, removes what she made and signs out; then the
// administrator of equipe-e2e (made by the step c9 of test/e2e) sees only
// her tenant. The model is an instance dedicated to equipe-demo, served
// under its own name: a second shared instance of an entry the platform
// already serves would be in alias conflict and serve nothing, by design.
// The journey writes nothing to default, chat or equipe-e2e; equipe-demo,
// with its instance, is deleted by the journey, and again by the step
// c10_console_browser when the journey stops on the way.
//
// While the value of the key is in the page (and while the sign-in page of
// Keycloak holds the typed password, fixtures.ts), no assertion on a
// locator: a failed one writes an ARIA snapshot of the page into
// error-context.md, whatever PLAYWRIGHT_NO_COPY_PROMPT says. Actions and
// waitFor only, their errors replaced by a neutral one.

const TEAM = "equipe-demo";
const SCENARIO_TEAM = "equipe-e2e";
const MODEL = "qwen2.5-0.5b-instruct";
const INSTANCE = "qwen-demo";
// The name equipe-demo calls it by (operator: ServedModelName, <tenant>/<model>).
const SERVED = `${TEAM}/${MODEL}`;
const KEY = "demo-web";
// The view « Coûts (FinOps) » (platform-core/components/monitoring/dashboards/costs.json).
const COST_PANEL = "Coût par locataire sur la période";

// The serial journey: the second test runs after the first, each in its own
// browser context (no session shared).
test.describe.configure({ mode: "serial" });

const nav = (page: Page) => page.getByRole("navigation", { name: "Navigation principale" });
const status = (page: Page, text: string) => page.getByRole("main").getByRole("status").filter({ hasText: text });

async function open(page: Page, link: string, heading: string): Promise<void> {
  await nav(page).getByRole("link", { name: link, exact: true }).click();
  await expect(page.getByRole("main").getByRole("heading", { level: 1, name: heading })).toBeVisible({ timeout: 30_000 });
}

test("l'administrateur de la plateforme joue la démonstration dans la console", async ({ page, origins }) => {
  test.setTimeout(20 * 60_000);
  const main = page.getByRole("main");

  await test.step("connexion par la page de Keycloak, vue d'ensemble", async () => {
    await signIn(page, origins, "admin");
    await expect(main.getByRole("heading", { level: 1, name: "Vue d'ensemble" })).toBeVisible({ timeout: 30_000 });
  });

  await test.step(`création de ${TEAM}`, async () => {
    await open(page, "Locataires", "Locataires");
    await page.getByRole("button", { name: "Créer un locataire" }).click();
    await page.getByLabel("Nom", { exact: true }).fill(TEAM);
    await page.getByLabel("Nom affiché").fill("Équipe démo");
    await page.getByLabel("Quota de jetons par mois").fill("1000000");
    await page.getByLabel("Modèles autorisés").fill("chat-default");
    await page.getByRole("button", { name: "Créer le locataire" }).click();
    await expect(status(page, `Locataire « ${TEAM} » créé.`)).toBeVisible({ timeout: 60_000 });
    await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(`jazo tenant create '${TEAM}'`);
  });

  await test.step(`${TEAM} prêt`, async () => {
    const row = main.getByRole("table", { name: "Locataires" }).getByRole("row").filter({ has: page.getByRole("link", { name: TEAM, exact: true }) });
    // The list reads again while a tenant is not ready; a dedicated model and
    // a key need a ready tenant.
    await expect(row).toContainText("Prêt", { timeout: 3 * 60_000 });
  });

  await test.step(`déploiement de ${INSTANCE} (${MODEL}) dédié à ${TEAM}, en service`, async () => {
    // Before the key: the API adds the served name to the allowed models of
    // the tenant with the deployment, so the key made next carries it from
    // the start (the operator would also update an older key in place).
    await open(page, "Modèles", "Modèles");
    await page.getByRole("table", { name: "Catalogue" }).getByRole("button", { name: `Déployer ${MODEL}`, exact: true }).click();
    const dialog = page.getByRole("dialog", { name: `Déployer ${MODEL}` });
    await dialog.getByLabel("Nom de l'instance").fill(INSTANCE);
    await dialog.getByLabel("Destination").selectOption(TEAM);
    await dialog.getByRole("button", { name: "Déployer" }).click();
    await expect(dialog).toBeHidden({ timeout: 60_000 });
    await expect(status(page, `Déploiement de « ${INSTANCE} » demandé`)).toBeVisible();
    await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(
      `jazo model deploy '${MODEL}' --name '${INSTANCE}' --tenant '${TEAM}'`,
    );
    await main.getByLabel("Locataire", { exact: true }).selectOption(TEAM);
    const row = page.getByRole("table", { name: "Modèles dédiés" }).getByRole("row").filter({ has: page.getByText(INSTANCE, { exact: true }) });
    // Weights downloaded and the engine started on the CPU (the e2e gives the
    // dedicated instance of (d) 6 minutes).
    await expect(row).toContainText("En service", { timeout: 9 * 60_000 });
    await expect(row).toContainText(SERVED);
    await expect(row).not.toContainText("conflit d'alias");
  });

  let key = "";
  await test.step(`création d'une clé pour ${TEAM}`, async () => {
    await open(page, "Clés API", "Clés API");
    await main.getByLabel("Locataire").selectOption(TEAM);
    await page.getByRole("button", { name: "Créer une clé" }).click();
    const dialog = page.getByRole("dialog", { name: `Nouvelle clé pour « ${TEAM} »` });
    await dialog.getByLabel("Nom de la clé").fill(KEY);
    await dialog.getByRole("button", { name: "Créer la clé" }).click();
    // From here to the closing of the dialog, the value is in the page:
    // actions and waitFor only (see the top of this file).
    const shown = page.getByRole("dialog", { name: `Clé « ${KEY} » créée` });
    try {
      // The value is read from the page once, kept in this variable only.
      key = ((await shown.getByRole("region", { name: "Valeur de la clé" }).locator("code").textContent({ timeout: 90_000 })) ?? "").trim();
      if (key === "") {
        throw new Error("empty");
      }
      await shown.getByRole("button", { name: "Fermer" }).click();
      await shown.waitFor({ state: "hidden", timeout: 15_000 });
    } catch {
      throw new Error(`boîte « Clé « ${KEY} » créée » : valeur non lue ou boîte restée ouverte (détail omis : la page porte la valeur de la clé)`);
    }
    // Gone from the document once the dialog is closed; only then do the
    // assertions on locators resume.
    if ((await page.content()).includes(key)) {
      throw new Error("valeur de la clé encore dans le document après la fermeture de sa boîte");
    }
    await expect(status(page, `Clé « ${KEY} » créée pour « ${TEAM} ».`)).toBeVisible();
    await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(`jazo key create '${KEY}' --tenant '${TEAM}'`);
  });

  await test.step(`la clé obtient une complétion de ${SERVED} par la passerelle (depuis le test, hors de la page)`, async () => {
    let reply = "";
    // The key is issued; LiteLLM may take a few seconds to accept it and to
    // route the name of the new instance.
    await expect
      .poll(
        async () => {
          const r = await completion(origins, key, SERVED);
          reply = r.reply;
          return r.status;
        },
        { message: `complétion de ${SERVED} avec la clé créée`, timeout: 2 * 60_000, intervals: [5_000] },
      )
      .toBe(200);
    expect(reply.trim().length > 0, "réponse de la complétion").toBe(true);
    key = "";
  });

  await test.step("le journal d'audit montre l'appel", async () => {
    await open(page, "Journal d'audit", "Journal d'audit");
    const filters = main.getByRole("form", { name: "Filtres du journal" });
    await filters.getByLabel("Locataire").selectOption(TEAM);
    const row = main.getByRole("table", { name: "Journal d'audit" }).getByRole("row").filter({ hasText: KEY });
    // An entry reaches Loki within seconds (the e2e allows 90 s).
    await expect(async () => {
      await main.getByRole("button", { name: "Actualiser" }).click();
      await expect(row.first()).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 3 * 60_000, intervals: [10_000] });
    await expect(row.first()).toContainText(TEAM);
    await expect(row.first()).toContainText(SERVED);
  });

  await test.step("l'écran des vues affiche dans son cadre la vue « Coûts (FinOps) »", async () => {
    await open(page, "Vues Grafana", "Vues Grafana");
    const navigations: string[] = [];
    page.on("framenavigated", (f) => {
      if (f === page.mainFrame()) {
        navigations.push(new URL(f.url()).origin);
      }
    });
    await main.getByRole("tab", { name: "Coûts (FinOps)" }).click();
    await expect(main.locator("iframe")).toHaveAttribute("title", "Vue Grafana : Coûts (FinOps)");
    // Compared as parsed URLs: the public address of the cloud profile spells
    // its port (":443"), which names the same page as the address without it.
    await expect
      .poll(async () => new URL((await main.locator("iframe").getAttribute("src")) ?? "about:blank").href)
      .toBe(`${origins.grafana}/d/jazo-costs?kiosk`);
    // Redirects through Keycloak (its session of the console sign-in), then
    // Grafana loads: a wide delay.
    await expect(page.frameLocator("iframe").getByText(COST_PANEL, { exact: true }).first()).toBeVisible({ timeout: 2 * 60_000 });
    // The window of the console stayed where it was.
    expect(new URL(page.url()).origin).toBe(origins.console);
    expect(new URL(page.url()).pathname).toBe("/vues/");
    expect(navigations.filter((o) => o !== origins.console)).toEqual([]);
  });

  await test.step(`suppression de ${TEAM}, son instance avec elle`, async () => {
    await page.goto(`${origins.console}/locataires/detail/?nom=${TEAM}`);
    await expect(main.getByRole("heading", { level: 1, name: TEAM })).toBeVisible({ timeout: 30_000 });
    await page.getByRole("button", { name: "Supprimer", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: `Supprimer le locataire « ${TEAM} »` });
    await dialog.getByLabel(`Tapez « ${TEAM} » pour confirmer`).fill(TEAM);
    await dialog.getByRole("button", { name: "Supprimer définitivement" }).click();
    await expect(status(page, `Suppression du locataire « ${TEAM} » demandée.`)).toBeVisible({ timeout: 60_000 });
    await expect(main.getByRole("region", { name: "Commande équivalente" }).first()).toContainText(`jazo tenant delete '${TEAM}' --yes`);
  });

  await test.step("déconnexion : retour à la page de connexion de Keycloak", async () => {
    await page.getByRole("button", { name: "Se déconnecter" }).click();
    // Keycloak ends its session and sends the browser back to the console,
    // which, without a session, sends it to the sign-in page.
    await page.waitForURL((u) => u.origin === origins.auth, { timeout: 60_000 });
    await expect(page.locator("#username")).toBeVisible({ timeout: 60_000 });
  });
});

test(`l'administrateur de ${SCENARIO_TEAM} ne voit que son locataire, ni les vues, ni l'utilisateur final`, async ({ page, origins }) => {
  test.setTimeout(5 * 60_000);
  const main = page.getByRole("main");
  await signIn(page, origins, "tenantAdmin");

  await open(page, "Locataires", "Locataires");
  const tenants = main.getByRole("table", { name: "Locataires" });
  await expect(tenants.getByRole("link", { name: SCENARIO_TEAM, exact: true })).toBeVisible();
  await expect(tenants.getByRole("link")).toHaveCount(1);

  await expect(nav(page).getByRole("link", { name: "Vues Grafana" })).toHaveCount(0);
  await page.goto(`${origins.console}/vues/`);
  await expect(main.getByRole("heading", { level: 1, name: "Introuvable" })).toBeVisible({ timeout: 30_000 });
  await expect(main.locator("iframe")).toHaveCount(0);

  await open(page, "Journal d'audit", "Journal d'audit");
  const journal = main.getByRole("table", { name: "Journal d'audit" });
  await expect(journal.getByRole("columnheader", { name: "Heure" })).toBeVisible({ timeout: 30_000 });
  await expect(journal.getByRole("columnheader", { name: "Utilisateur final" })).toHaveCount(0);
  await expect(main.getByRole("form", { name: "Filtres du journal" }).getByLabel("Utilisateur final")).toHaveCount(0);
  await expect(main.getByRole("form", { name: "Filtres du journal" }).getByLabel("Locataire")).toHaveValue(SCENARIO_TEAM);
});
