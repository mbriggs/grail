import { defineConfig } from "@playwright/test"

export default defineConfig({
  outputDir: "results",
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  reporter: "line",
  use: {
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
})
