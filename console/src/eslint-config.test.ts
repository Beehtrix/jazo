// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// @vitest-environment node
import { fileURLToPath } from "node:url";

import { ESLint } from "eslint";
import { describe, expect, it } from "vitest";

// The guards of eslint.config.mjs, run on code given as text (no file is
// written): a browser spec must take test from ./fixtures, whose automatic
// fixture refuses any request outside 127.0.0.1.
const cwd = fileURLToPath(new URL("..", import.meta.url));
const eslint = new ESLint({ cwd });

const guards = ["@typescript-eslint/no-restricted-imports", "no-restricted-syntax"];

async function restrictedImports(code: string, filePath = "e2e/zz-probe.spec.ts"): Promise<string[]> {
  const [result] = await eslint.lintText(code, { filePath });
  return (result?.messages ?? []).filter((m) => guards.includes(m.ruleId ?? "")).map((m) => m.message);
}

describe("eslint.config.mjs, e2e specs", () => {
  it.each([
    'import { test } from "@playwright/test";\nvoid test;\n',
    'import test from "@playwright/test";\nvoid test;\n',
    'import * as pw from "@playwright/test";\nvoid pw;\n',
    'import { test } from "playwright/test";\nvoid test;\n',
    'import test from "playwright/test";\nvoid test;\n',
    'import { expect } from "@playwright/test";\nvoid expect;\n',
    'export { test } from "@playwright/test";\n',
  ])("refuses a value import of Playwright's test module: %s", async (code) => {
    const messages = await restrictedImports(code);
    expect(messages).toHaveLength(1);
    expect(messages[0]).toContain("./fixtures");
  }, 30_000);

  it.each([
    'import type { Page } from "@playwright/test";\nexport type P = Page;\n',
    'import { type Page } from "playwright/test";\nexport type P = Page;\n',
    'import { test, expect } from "./fixtures";\nvoid test;\nvoid expect;\n',
  ])("allows type imports and ./fixtures: %s", async (code) => {
    expect(await restrictedImports(code)).toEqual([]);
  }, 30_000);

  it("leaves the fixtures themselves free to import Playwright", async () => {
    expect(await restrictedImports('import { test as base } from "@playwright/test";\nvoid base;\n', "e2e/fixtures.ts")).toEqual([]);
  }, 30_000);

  it.each([
    'export { test } from "@playwright/test";\n',
    'import { test } from "playwright/test";\nexport const t = test;\n',
  ])("refuses the same in a helper of e2e that is not a spec: %s", async (code) => {
    const messages = await restrictedImports(code, "e2e/zz-helper.ts");
    expect(messages).toHaveLength(1);
    expect(messages[0]).toContain("./fixtures");
  }, 30_000);

  it.each([
    ["a spec", "e2e/zz-probe.spec.ts", 'export async function f() {\n  return import("@playwright/test");\n}\n'],
    ["a helper", "e2e/zz-helper.ts", 'export async function f() {\n  return import("playwright/test");\n}\n'],
    ["a sub-path", "e2e/zz-helper.ts", 'export async function f() {\n  return import("@playwright/test/reporter");\n}\n'],
    ["a template literal", "e2e/zz-probe.spec.ts", "export async function f() {\n  return import(`@playwright/test`);\n}\n"],
    ["a template literal of playwright/test", "e2e/zz-helper.ts", "export async function f() {\n  return import(`playwright/test`);\n}\n"],
  ])("refuses a dynamic import of Playwright's test module in %s", async (_what, file, code) => {
    const messages = await restrictedImports(code, file);
    expect(messages).toHaveLength(1);
    expect(messages[0]).toContain("./fixtures");
  }, 30_000);

  it.each([
    'export async function f() {\n  return import("node:crypto");\n}\n',
    "export async function f() {\n  return import(`node:crypto`);\n}\n",
  ])("leaves a dynamic import of another module alone: %s", async (code) => {
    expect(await restrictedImports(code)).toEqual([]);
  }, 30_000);
});

// The journey of make e2e (e2e-cluster, playwright.cluster.config.ts) is
// held to the same rule: its fixtures refuse any request outside the
// console, Keycloak and Grafana of the cluster.
describe("eslint.config.mjs, e2e-cluster specs", () => {
  it.each([
    ["a spec", "e2e-cluster/zz-probe.spec.ts", 'import { test } from "@playwright/test";\nvoid test;\n'],
    ["a spec, default import", "e2e-cluster/zz-probe.spec.ts", 'import test from "playwright/test";\nvoid test;\n'],
    ["a helper", "e2e-cluster/zz-helper.ts", 'export { test } from "@playwright/test";\n'],
    ["a dynamic import", "e2e-cluster/zz-helper.ts", 'export async function f() {\n  return import("@playwright/test");\n}\n'],
  ])("refuses a value import of Playwright's test module in %s", async (_what, file, code) => {
    const messages = await restrictedImports(code, file);
    expect(messages).toHaveLength(1);
    expect(messages[0]).toContain("./fixtures");
  }, 30_000);

  it("allows type imports and ./fixtures", async () => {
    expect(
      await restrictedImports(
        'import type { Page } from "@playwright/test";\nimport { test } from "./fixtures";\nexport type P = Page;\nvoid test;\n',
        "e2e-cluster/zz-probe.spec.ts",
      ),
    ).toEqual([]);
  }, 30_000);

  it("leaves its fixtures free to import Playwright", async () => {
    expect(await restrictedImports('import { test as base } from "@playwright/test";\nvoid base;\n', "e2e-cluster/fixtures.ts")).toEqual([]);
  }, 30_000);
});
