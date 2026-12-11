import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './tests',
  timeout: 30_000,
  expect: { timeout: 10_000 },
  use: { baseURL: 'http://127.0.0.1:18080' },
  webServer: {
    command: 'go run ../cmd/webdemo -addr :18080',
    url: 'http://127.0.0.1:18080/health',
    reuseExistingServer: true,
    timeout: 60_000,
  },
});
