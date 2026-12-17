import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './tests',
  workers: 1,
  timeout: 30_000,
  expect: { timeout: 10_000 },
  use: { baseURL: 'http://127.0.0.1:18080' },
  webServer: [
    {
      command: 'go run ../cmd/webdemo -addr :18080',
      url: 'http://127.0.0.1:18080/health',
      reuseExistingServer: true,
      timeout: 60_000,
    },
    {
      command: 'go run ../cmd/webdemo -addr :18081 -token secret',
      url: 'http://127.0.0.1:18081/health',
      reuseExistingServer: true,
      timeout: 60_000,
    },
  ],
});
