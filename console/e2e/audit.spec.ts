// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import type { Page, Request } from "@playwright/test";

import { CONSOLE_ORIGIN, expect, failBackend, loginAs, resetBackend, test } from "./fixtures";
import { injectedElements, watchDialogs } from "./hostile";

test.beforeEach(async () => {
  await resetBackend();
});

const AUDIT = `${CONSOLE_ORIGIN}/api/v1/audit?`;
const ERASURES = `${CONSOLE_ORIGIN}/api/v1/audit/erasures`;
const journal = (page: Page) => page.getByRole("table", { name: "Journal d'audit" });

// auditReads records the reads of the journal (GET /api/v1/audit?...) and of
// the erasure requests from now on.
function auditReads(page: Page): { journal: URL[]; erasures: number } {
  const seen = { journal: [] as URL[], erasures: 0 };
  page.on("request", (r: Request) => {
    if (r.url().startsWith(AUDIT)) {
      seen.journal.push(new URL(r.url()));
    } else if (r.url() === ERASURES) {
      seen.erasures++;
    }
  });
  return seen;
}

async function optionTexts(page: Page, label: string): Promise<string[]> {
  return page.getByLabel(label).locator("option").allTextContents();
}

test("l'administrateur lit le journal de toute la plateforme, valeurs hostiles comprises, puis le filtre", async ({ page }) => {
  const dialogs = watchDialogs(page);
  const reads = auditReads(page);
  await loginAs(page, "admin");
  await page.getByRole("navigation", { name: "Navigation principale" }).getByRole("link", { name: "Journal d'audit" }).click();
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { level: 1, name: "Journal d'audit" })).toBeVisible();
  await expect(main.getByText("100 entrées, les plus récentes d'abord.")).toBeVisible();
  await expect(journal(page).getByRole("row")).toHaveCount(101);
  await expect(journal(page).getByRole("columnheader", { name: "Utilisateur final" })).toBeVisible();
  await expect(journal(page)).toContainText("alice@equipe-a.example");
  expect(await optionTexts(page, "Locataire")).toEqual(["Tous", "Appels sans équipe", "chat", "default", "equipe-a", "equipe-b", "hostile"]);
  expect(await optionTexts(page, "Période")).toEqual(["1 h", "24 h", "7 jours", "30 jours"]);

  // Hostile values of the seed (cmd/jazo-api-dev, auditEntries): text, cut.
  await expect(journal(page)).toContainText("<script>window.__xss=1</script>");
  await expect(journal(page)).toContainText(`<img src=x onerror="window.__xss=1">`);
  expect(await injectedElements(page)).toBe(0);
  expect(await page.evaluate("window.__xss")).toBeUndefined();
  const longest = await journal(page)
    .locator("td")
    .evaluateAll((cells) => Math.max(...cells.map((c) => Array.from(c.textContent ?? "").length)));
  expect(longest).toBeLessThanOrEqual(81);

  // Read once on display, never by itself.
  await page.waitForLoadState("networkidle");
  expect(reads.journal).toHaveLength(1);
  expect([...reads.journal[0]!.searchParams.keys()]).toEqual(["since", "until", "limit"]);
  expect(reads.journal[0]!.searchParams.get("limit")).toBe("100");

  await page.getByLabel("Locataire").selectOption("equipe-a");
  await page.getByLabel("Statut").selectOption("Échec");
  await page.getByLabel("Période").selectOption("30 jours");
  await page.getByLabel("Nombre d'entrées").selectOption("500");
  expect(reads.journal).toHaveLength(1);
  await main.getByRole("button", { name: "Actualiser" }).click();
  await expect.poll(() => reads.journal.length).toBe(2);
  const q = reads.journal[1]!.searchParams;
  expect([q.get("tenant"), q.get("status"), q.get("limit"), q.has("end_user"), q.has("model")]).toEqual(["equipe-a", "failure", "500", false, false]);
  expect(Date.parse(q.get("until")!) - Date.parse(q.get("since")!)).toBe(30 * 24 * 3600 * 1000);
  const rows = journal(page).getByRole("row");
  await expect(rows.nth(1)).toContainText("Échec");
  for (const status of await journal(page).locator("tbody tr td:nth-child(8)").allTextContents()) {
    expect(status).toBe("Échec");
  }
  for (const tenant of await journal(page).locator("tbody tr td:nth-child(2)").allTextContents()) {
    expect(tenant).toBe("equipe-a");
  }
  await expect(main.getByRole("region", { name: "Commande équivalente" }).first().locator("code")).toHaveText(
    `jazo audit --tenant 'equipe-a' --status failure --since 720h --until ${q.get("until")} --limit 500`,
  );
  await expect(main.getByRole("alert")).toHaveCount(0);
  expect(dialogs).toEqual([]);
});

test("l'administrateur voit les demandes d'effacement en lecture, avec la commande en texte et sans bouton", async ({ page }) => {
  const requests: string[] = [];
  page.on("request", (r) => requests.push(`${r.method()} ${r.url()}`));
  await loginAs(page, "admin");
  await page.goto("/audit/");
  const section = page.getByRole("region", { name: "Demandes d'effacement" });
  const table = section.getByRole("table", { name: "Demandes d'effacement" });
  await expect(table.getByRole("row")).toHaveCount(5);
  await expect(table).toContainText("En cours (40 %)");
  await expect(table).toContainText("Appels sans équipe");
  await expect(table).toContainText("demande hors de jazo audit erase");
  await expect(section.getByText("jazo audit erase --tenant <nom>", { exact: true })).toBeVisible();
  await expect(section.getByRole("button")).toHaveText(["Copier"]);
  await expect(section.getByRole("region", { name: "Commande équivalente" })).toContainText("jazo audit erasures");
  await page.waitForLoadState("networkidle");
  // Read-only: no write to the API from this screen.
  expect(requests.filter((r) => r.includes("/api/v1/") && !r.startsWith("GET "))).toEqual([]);
});

test("chef-a lit le journal de equipe-a, sans utilisateur final ni demandes d'effacement", async ({ page }) => {
  const reads = auditReads(page);
  await loginAs(page, "chef-a");
  await page.goto("/audit/");
  const main = page.getByRole("main");
  await expect(journal(page).getByRole("row").nth(1)).toBeVisible();
  expect(await optionTexts(page, "Locataire")).toEqual(["equipe-a"]);
  await expect(main.getByLabel("Utilisateur final")).toHaveCount(0);
  await expect(journal(page).getByRole("columnheader")).toHaveText([
    "Heure",
    "Locataire",
    "Clé",
    "Modèle demandé",
    "Modèle servi",
    "Jetons (entrée / sortie)",
    "Latence",
    "Statut",
    "Code d'erreur",
  ]);
  for (const tenant of await journal(page).locator("tbody tr td:nth-child(2)").allTextContents()) {
    expect(tenant).toBe("equipe-a");
  }
  await expect(journal(page)).not.toContainText("@equipe-a.example");
  // Hostile values reach a tenant administrator too: text.
  await expect(journal(page)).toContainText("<script>window.__xss=1</script>");
  expect(await injectedElements(page)).toBe(0);

  await page.getByLabel("Statut").selectOption("Succès");
  await main.getByRole("button", { name: "Actualiser" }).click();
  await expect.poll(() => reads.journal.length).toBe(2);
  await page.waitForLoadState("networkidle");
  expect(reads.journal.every((u) => u.searchParams.get("tenant") === "equipe-a" && !u.searchParams.has("end_user"))).toBe(true);
  expect(reads.erasures).toBe(0);
  await expect(main.getByRole("region", { name: "Demandes d'effacement" })).toHaveCount(0);
  const last = reads.journal[1]!.searchParams;
  await expect(main.getByRole("region", { name: "Commande équivalente" }).locator("code")).toHaveText(
    `jazo audit --tenant 'equipe-a' --status success --since 1h --until ${last.get("until")}`,
  );
});

test("lecteur-a n'a pas d'écran « Journal d'audit » : absent du menu, « Introuvable » à son adresse", async ({ page }) => {
  const reads = auditReads(page);
  await loginAs(page, "lecteur-a");
  await expect(page.getByRole("navigation", { name: "Navigation principale" }).getByRole("link", { name: "Journal d'audit" })).toHaveCount(0);
  await page.goto("/audit/");
  await expect(page.getByRole("main").getByRole("heading", { level: 1, name: "Introuvable" })).toBeVisible();
  await page.waitForLoadState("networkidle");
  expect(reads.journal).toEqual([]);
  expect(reads.erasures).toBe(0);
});

test("un filtre refusé par l'API (400) : son message s'affiche", async ({ page }) => {
  await loginAs(page, "admin");
  await page.goto("/audit/");
  await expect(journal(page).getByRole("row").nth(1)).toBeVisible();
  await page.getByLabel("Modèle demandé").fill("mod èle");
  await page.getByRole("main").getByRole("button", { name: "Actualiser" }).click();
  await expect(page.getByRole("main").getByRole("alert")).toContainText("Paramètre model invalide.");
  await expect(journal(page)).toHaveCount(0);
});

test("Loki arrêté : bandeau sur le journal, les autres écrans répondent", async ({ page }) => {
  await failBackend("loki");
  await loginAs(page, "admin");
  await page.goto("/audit/");
  const main = page.getByRole("main");
  await expect(main.getByRole("alert")).toHaveCount(2);
  await expect(main.getByRole("alert").first()).toContainText("Le journal d'audit est momentanément injoignable");
  await expect(journal(page)).toHaveCount(0);
  await expect(main.getByRole("button", { name: "Actualiser" })).toBeEnabled();

  const nav = page.getByRole("navigation", { name: "Navigation principale" });
  await nav.getByRole("link", { name: "Clés API" }).click();
  await expect(page.getByRole("table", { name: "Clés API" })).toBeVisible();
  await expect(main.getByRole("alert")).toHaveCount(0);
  await nav.getByRole("link", { name: "Vue d'ensemble" }).click();
  await expect(main.getByRole("region", { name: "Coût horaire" })).toBeVisible();
  await expect(main.getByRole("alert")).toHaveCount(0);
});

test("la commande équivalente reprend la lecture appliquée : période, statut, nombre d'entrées, utilisateur final pour l'administrateur", async ({ page }) => {
  const reads = auditReads(page);
  await loginAs(page, "admin");
  await page.goto("/audit/");
  const main = page.getByRole("main");
  const command = main.getByRole("region", { name: "Commande équivalente" }).first().locator("code");
  await expect(journal(page).getByRole("row").nth(1)).toBeVisible();
  await expect.poll(() => reads.journal.length).toBe(1);
  await expect(command).toHaveText(`jazo audit --since 1h --until ${reads.journal[0]!.searchParams.get("until")}`);

  await page.getByLabel("Période").selectOption("7 jours");
  await page.getByLabel("Statut").selectOption("Succès");
  await page.getByLabel("Nombre d'entrées").selectOption("1\u202f000");
  await page.getByLabel("Utilisateur final").fill("alice@equipe-a.example");
  // Not applied yet: the command still describes the table shown.
  await expect(command).toHaveText(`jazo audit --since 1h --until ${reads.journal[0]!.searchParams.get("until")}`);
  await main.getByRole("button", { name: "Actualiser" }).click();
  await expect.poll(() => reads.journal.length).toBe(2);
  const q = reads.journal[1]!.searchParams;
  expect([q.get("status"), q.get("limit"), q.get("end_user")]).toEqual(["success", "1000", "alice@equipe-a.example"]);
  await expect(command).toHaveText(`jazo audit --status success --end-user 'alice@equipe-a.example' --since 168h --until ${q.get("until")} --limit 1000`);
});

test("chef-a voit une commande bornée à son équipe, sans utilisateur final", async ({ page }) => {
  const reads = auditReads(page);
  await loginAs(page, "chef-a");
  await page.goto("/audit/");
  const main = page.getByRole("main");
  await expect(journal(page).getByRole("row").nth(1)).toBeVisible();
  await page.getByLabel("Période").selectOption("30 jours");
  await page.getByLabel("Nombre d'entrées").selectOption("500");
  await main.getByRole("button", { name: "Actualiser" }).click();
  await expect.poll(() => reads.journal.length).toBe(2);
  const command = main.getByRole("region", { name: "Commande équivalente" }).locator("code");
  await expect(command).toHaveText(`jazo audit --tenant 'equipe-a' --since 720h --until ${reads.journal[1]!.searchParams.get("until")} --limit 500`);
  await expect(command).not.toContainText("--end-user");
});
