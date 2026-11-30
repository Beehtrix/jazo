// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import react from "@vitejs/plugin-react";
import { fileURLToPath } from "node:url";

import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],
  // The @/ imports of tsconfig.json.
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  test: {
    environment: "jsdom",
    // next/link adds the trailing slash of next.config.ts (trailingSlash) as
    // the build does: the tests see the addresses the console serves.
    env: { __NEXT_TRAILING_SLASH: "true" },
    include: ["src/**/*.test.{ts,tsx}"],
    restoreMocks: true,
    // Testing Library unmounts after each test (no Vitest globals here).
    setupFiles: ["./vitest.setup.ts"],
  },
});
