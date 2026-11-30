// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import nextCoreWebVitals from "eslint-config-next/core-web-vitals";
import nextTypescript from "eslint-config-next/typescript";

// Global constraints of J3c: nothing from the API in the browser storage, no
// HTML built from strings, no eval, no remote font (ADR 0012).
const storage = "Rien de l'API dans le stockage du navigateur (ADR 0012).";
const html = "Toute valeur est rendue comme du texte (ADR 0012).";
const playwrightTest =
  "Importez test et expect depuis ./fixtures : il vérifie qu'aucune requête ne sort des origines attendues (127.0.0.1 pour e2e, la console, Keycloak et Grafana du cluster pour e2e-cluster).";

const config = [
  ...nextCoreWebVitals,
  ...nextTypescript,
  {
    ignores: ["node_modules/**", ".next/**", "out/**", "next-env.d.ts"],
  },
  {
    rules: {
      "no-eval": "error",
      "no-implied-eval": "error",
      "no-new-func": "error",
      "react/no-danger": "error",
      "no-restricted-globals": [
        "error",
        { name: "localStorage", message: storage },
        { name: "sessionStorage", message: storage },
        { name: "indexedDB", message: storage },
        { name: "eval", message: html },
      ],
      "no-restricted-properties": [
        "error",
        { object: "window", property: "localStorage", message: storage },
        { object: "window", property: "sessionStorage", message: storage },
        { object: "window", property: "indexedDB", message: storage },
        { object: "globalThis", property: "localStorage", message: storage },
        { object: "globalThis", property: "sessionStorage", message: storage },
        { object: "globalThis", property: "indexedDB", message: storage },
        { object: "document", property: "cookie", message: storage },
        { property: "innerHTML", message: html },
        { property: "outerHTML", message: html },
        { property: "insertAdjacentHTML", message: html },
      ],
      "no-restricted-imports": [
        "error",
        { paths: [{ name: "next/font/google", message: "Aucune police distante : pile de polices du système (ADR 0012)." }] },
      ],
    },
  },
  {
    // Every browser test goes through the test of ./fixtures, whose automatic
    // fixture fails on any request outside 127.0.0.1 (e2e, against
    // jazo-api-dev) or outside the console, Keycloak and Grafana of the
    // cluster (e2e-cluster, the journey of make e2e) (Global Constraints of
    // J3c): the test of Playwright would skip that check. No file of e2e or
    // e2e-cluster but their fixtures.ts imports a value of Playwright's test
    // module, under any of its names (named, default or namespace import,
    // re-export: a helper could hand it to a spec); types stay allowed. A
    // dynamic import() of it is refused in every file of both folders.
    files: ["e2e/**/*.ts", "e2e-cluster/**/*.ts"],
    ignores: ["e2e/fixtures.ts", "e2e-cluster/fixtures.ts"],
    rules: {
      "@typescript-eslint/no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              group: ["@playwright/test", "@playwright/test/*", "playwright/test", "playwright/test/*"],
              allowTypeImports: true,
              message: playwrightTest,
            },
          ],
        },
      ],
    },
  },
  {
    files: ["e2e/**/*.ts", "e2e-cluster/**/*.ts"],
    rules: {
      "no-restricted-syntax": [
        "error",
        {
          selector: "ImportExpression[source.value=/^(@playwright\\/test|playwright\\/test)(\\/.*)?$/]",
          message: playwrightTest,
        },
        {
          // The same module named by a template literal without expression.
          selector:
            "ImportExpression > TemplateLiteral[expressions.length=0][quasis.0.value.cooked=/^(@playwright\\/test|playwright\\/test)(\\/.*)?$/]",
          message: playwrightTest,
        },
      ],
    },
  },
];

export default config;
