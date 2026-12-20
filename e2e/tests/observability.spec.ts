import { test, expect } from '@playwright/test';

async function openPro(page: import('@playwright/test').Page) {
  await page.locator('details.pro-menu').evaluate((el) => { (el as HTMLDetailsElement).open = true; });
}

test('system health and pro observability pages render', async ({ page }) => {
  await page.goto('/');
  await page.locator('details.system-details summary').click();
  const status = page.locator('#obs-status');
  await expect(status).toContainText('Daemon OK');
  await expect(status).toContainText('DRIFT WARN');
  await expect(status).toContainText('quote drift detected');
  await expect(status).toContainText('Recent agent decisions');

  for (const nav of [
    { link: 'Audit', url: /\/obs\/audit/, text: 'bot.started' },
    { link: 'Trades', url: /\/obs\/trades/, text: 'ETHUSDT' },
    { link: 'Decisions', url: /\/obs\/decisions/, text: 'Start grid' },
    { link: 'History', url: /\/obs\/history/, text: 'Equity history' },
    { link: 'Forecast & News', url: /\/obs\/forecast/, text: 'Demo headline' },
    { link: 'Logs', url: /\/obs\/logs/, text: 'INFO webdemo started' },
    { link: 'Agent timeline', url: /\/obs\/agent/, text: 'Agent timeline' },
  ]) {
    await openPro(page);
    await page.getByRole('link', { name: nav.link }).click();
    await expect(page).toHaveURL(nav.url);
    await expect(page.locator('body')).toContainText(nav.text);
  }
  await expect(page.locator('body')).toContainText('started bot bot-1');

  await openPro(page);
  await page.getByRole('link', { name: 'Alerts' }).click();
  await expect(page).toHaveURL(/\/obs\/alerts/);
  await expect(page.locator('body')).toContainText('reconcile_drift');
  await expect(page.locator('body')).toContainText('quote drift detected');
});

test('overview chart renders prices, trade markers and activity', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('#chart canvas')).toBeVisible({ timeout: 10_000 });
  await expect(page.locator('#chart-price')).not.toHaveText('—');
  await expect(page.locator('.pair-chip.active')).toContainText('ETHUSDT');
  await page.locator('#interval-buttons button[data-interval="15m"]').click();
  await expect(page.locator('#interval-buttons button[data-interval="15m"]')).toHaveClass(/active/);
  const state = await page.evaluate(() => {
    const s = (window as any).__overview.chartState;
    return {
      hasData: !!(s && s.lastData && s.lastData.xs && s.lastData.xs.length),
      hasBuy: !!(s && s.lastData && s.lastData.buys && s.lastData.buys.some((v: any) => v !== null)),
      interval: s && s.interval,
    };
  });
  expect(state.hasData).toBe(true);
  expect(state.hasBuy).toBe(true);
  expect(state.interval).toBe('15m');
  await expect(page.locator('#activity-list')).toContainText('Bot bot-1 bought 0.0100 ETHUSDT');
  await expect(page.locator('#activity-list')).toContainText('Assistant:');
});

test('token query exchanges to cookie and pages work without token', async ({ page, request }) => {
  const resp = await request.get('http://127.0.0.1:18081/metrics');
  expect(resp.status()).toBe(401);

  await page.goto('http://127.0.0.1:18081/?token=secret');
  await expect(page).toHaveURL('http://127.0.0.1:18081/');
  await expect(page).toHaveTitle(/Gullveig/);
  await expect(page.locator('.big-metrics')).toContainText('Total PnL');
  await openPro(page);
  await page.getByRole('link', { name: 'Markets' }).click();
  await expect(page).toHaveURL(/\/markets/);
  await expect(page.locator('table')).toContainText('ETHUSDT');
  await openPro(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.locator('body')).toContainText('Risk limits');
});
