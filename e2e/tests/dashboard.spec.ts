import { test, expect } from '@playwright/test';

async function openPro(page: import('@playwright/test').Page) {
  await page.locator('details.pro-menu').evaluate((el) => { (el as HTMLDetailsElement).open = true; });
}

test('overview loads with market chart and primary actions', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveTitle(/Gullveig/);
  await expect(page.locator('#chart')).toBeVisible();
  await expect(page.locator('.big-metrics')).toBeVisible();
  await expect(page.getByRole('button', { name: '+ Start a bot' }).first()).toBeVisible();
  await expect(page.locator('details.pro-menu')).toBeVisible();
  const badges = page.locator('.mode-badges');
  await expect(badges).toContainText('TESTNET');
  await expect(badges).toContainText('NO TOKEN');
  await expect(badges).toContainText('LAN OPEN');
});

test('settings and backtest expose safety controls and protection fields', async ({ page }) => {
  await page.goto('/backtest');
  await expect(page.locator('input[name="maxLossPct"]')).toHaveValue('10.0');
  await expect(page.locator('input[name="maxShifts"]')).toHaveValue('10');
  await page.goto('/settings');
  await expect(page.locator('form[action="/ui/settings"]')).toHaveAttribute('onsubmit', /confirm/);
});

test('start a bot with the wizard then stop everything', async ({ page }) => {
  await page.goto('/');
  await page.locator('.js-start-bot').first().click();
  await expect(page.locator('#start-wizard')).toBeVisible();
  await page.locator('#wizard-submit').click();
  await expect(page.locator('.bot-card')).toContainText('ETHUSDT', { timeout: 10_000 });
  await expect(page.locator('.bot-card')).toContainText('Grid');

  page.once('dialog', (d) => d.accept());
  await page.locator('.js-stop-all').click();
  await expect(page.locator('.status-banner')).toContainText('Trading paused', { timeout: 10_000 });
  await expect(page.locator('.empty-state')).toContainText('No bots running');

  await page.locator('.js-resume').click();
  await expect(page.locator('.status-banner')).toContainText('No bots running', { timeout: 10_000 });
});

test('pro tools navigate to markets, settings and backtest', async ({ page }) => {
  await page.goto('/');
  await openPro(page);
  await page.getByRole('link', { name: 'Markets' }).click();
  await expect(page).toHaveURL(/\/markets/);
  await expect(page.locator('table')).toContainText('ETHUSDT');

  await openPro(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page).toHaveURL(/\/settings/);
  await expect(page.getByText('Risk limits')).toBeVisible();

  await openPro(page);
  await page.getByRole('link', { name: 'Backtest' }).click();
  await expect(page).toHaveURL(/\/backtest/);
  await expect(page.getByText('Backtest grid')).toBeVisible();
});
