import { test, expect } from '@playwright/test';

test('dashboard loads with chart and controls', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveTitle(/Gullveig/);
  await expect(page.locator('#chart')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Emergency stop' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start' })).toBeVisible();
});

test('start a bot via HTMX then emergency stop', async ({ page }) => {
  await page.goto('/');

  await page.getByRole('button', { name: 'Start' }).click();
  await expect(page.locator('#bots-table')).toContainText('ETHUSDT', { timeout: 10_000 });

  await page.getByRole('button', { name: 'Emergency stop' }).click();
  await expect(page.locator('#bots-table')).toContainText('No bots running', { timeout: 10_000 });
});
