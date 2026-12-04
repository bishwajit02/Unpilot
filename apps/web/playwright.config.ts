import { defineConfig } from "@playwright/test";

// E2E tests run against a live stack: `unpilot-dev` (api+gateway+orchestrator
// with Docker sandboxes) and `pnpm dev:web`. See README "Useful commands".
export default defineConfig({
  testDir: "./e2e",
  timeout: 120_000,
  expect: { timeout: 30_000 },
  use: {
    baseURL: process.env.UNPILOT_URL ?? "http://localhost:5173",
    viewport: { width: 1440, height: 900 },
    trace: "retain-on-failure",
  },
  outputDir: process.env.PW_OUTPUT ?? "test-results",
});
