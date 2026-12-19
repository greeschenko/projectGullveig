import { test, expect } from '@playwright/test';

test('metrics bar is a separate highlighted row with explicit profit', async ({ page }) => {
  await page.goto('/');
  const header = page.locator('header');
  await expect(header).not.toContainText('Reserved');
  const bar = page.locator('.metrics-bar');
  await expect(bar).toContainText('Reserved');
  await expect(bar).toContainText('Available');
  await expect(bar).toContainText('Bots equity');
  await expect(bar).toContainText('Total PnL');
  await expect(bar).toContainText('Fees');
});

test('bot detail shows PnL statistics and readable trade log', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: 'Resume' }).click();
  await page.getByRole('button', { name: 'Start' }).click();
  await expect(page.locator('#bots-table')).toContainText('ETHUSDT');
  await page.locator('#bots-table a').first().click();
  await expect(page.locator('body')).toContainText('Total PnL');
  await expect(page.locator('body')).toContainText('Trade log');
  await expect(page.locator('body')).toContainText('Strategy:');
  await expect(page.locator('#bot-live')).toContainText('Fees');
  await expect(page.locator('body')).toContainText('Cum PnL');
  await expect(page.locator('body')).toContainText('BUY');
  // cleanup
  await page.goto('/');
  await page.getByRole('button', { name: 'Emergency stop' }).click();
  await expect(page.locator('#bots-table')).toContainText('No bots running');
  await page.getByRole('button', { name: 'Resume' }).click();
});
