import { test, expect } from '@playwright/test';

test('overview shows simple metrics with detailed numbers behind Show details', async ({ page }) => {
  await page.goto('/');
  const header = page.locator('header');
  await expect(header).not.toContainText('Reserved');
  const metrics = page.locator('.big-metrics');
  await expect(metrics).toContainText('Total PnL');
  await expect(metrics).toContainText('In bots');
  await expect(metrics).toContainText('Free to use');
  await page.locator('#results details.expert summary').click();
  await expect(page.locator('#results')).toContainText('Realized profit');
  await expect(page.locator('#results')).toContainText('Fees paid');
  await expect(page.locator('#results')).toContainText('Starting value');
});

test('bot card starts a bot, chart shows its orders, bot detail shows statistics and log', async ({ page }) => {
  await page.goto('/');
  if (await page.locator('.js-resume').count()) await page.locator('.js-resume').click();
  await page.locator('.js-start-bot').first().click();
  await expect(page.locator('#start-wizard')).toBeVisible();
  await page.locator('#wizard-submit').click();
  const card = page.locator('.bot-card');
  await expect(card).toContainText('ETHUSDT', { timeout: 10_000 });
  await expect(card).toContainText('Now:');
  await expect(page.locator('#overview-live')).toContainText('Trading active');

  // Chart data should pick up the bot's open orders for the selected pair.
  await page.waitForFunction(() => {
    const s = (window as any).__overview.chartState;
    return !!(s && s.lastData && s.lastData.orders && s.lastData.orders.length > 0);
  }, null, { timeout: 10_000 });

  await card.locator('a.btn-link').click();
  await expect(page.locator('body')).toContainText('Total PnL');
  await expect(page.locator('body')).toContainText('Trade log');
  await expect(page.locator('body')).toContainText('Strategy:');
  await expect(page.locator('#bot-live')).toContainText('Fees');
  await expect(page.locator('body')).toContainText('Cum PnL');
  await expect(page.locator('body')).toContainText('BUY');
  await expect(page.locator('body')).toContainText('Protection');
  await expect(page.locator('body')).toContainText('Grid shifts used');
  await expect(page.locator('body')).toContainText('Recenter now');
  page.once('dialog', (d) => d.accept());
  await page.locator('.js-recenter-btn').click();
  await expect(page.locator('#recenter-msg')).toContainText('Recentered');

  // Cleanup: stop everything and resume for later tests.
  await page.goto('/');
  page.once('dialog', (d) => d.accept());
  await page.locator('.js-stop-all').click();
  await expect(page.locator('.status-banner')).toContainText('Trading paused', { timeout: 10_000 });
  await page.locator('.js-resume').click();
  await expect(page.locator('.status-banner')).toContainText('No bots running', { timeout: 10_000 });
});
