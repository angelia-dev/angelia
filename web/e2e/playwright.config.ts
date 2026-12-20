import { defineConfig, devices } from '@playwright/test'

// Run through e2e/run.sh (make e2e), which starts angelia and the fake OIDC provider
// and sets E2E_BASE_URL. The tests share one instance, so they run in order.
export default defineConfig({
  testDir: '.',
  fullyParallel: false,
  workers: 1,
  forbidOnly: Boolean(process.env.CI),
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 10_000 },
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
  use: {
    baseURL: process.env.E2E_BASE_URL ?? 'http://127.0.0.1:18080',
    trace: 'off',
    ...devices['Desktop Chrome'],
  },
})
