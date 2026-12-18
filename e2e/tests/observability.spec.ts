import { test, expect } from '@playwright/test';

test('observability status panel and history pages render', async ({ page }) => {
  await page.goto('/');
  const status = page.locator('#obs-status');
  await expect(status).toContainText('Daemon OK');
  await expect(status).toContainText('DRIFT WARN');
  await expect(status).toContainText('quote drift detected');
  await expect(status).toContainText('Recent agent decisions');

  await page.getByRole('link', { name: 'Audit' }).click();
  await expect(page).toHaveURL(/\/obs\/audit/);
  await expect(page.locator('table')).toContainText('bot.started');

  await page.getByRole('link', { name: 'Trades' }).click();
  await expect(page).toHaveURL(/\/obs\/trades/);
  await expect(page.locator('table')).toContainText('ETHUSDT');

  await page.getByRole('link', { name: 'Decisions' }).click();
  await expect(page).toHaveURL(/\/obs\/decisions/);
  await expect(page.locator('table')).toContainText('Start grid');

  await page.getByRole('link', { name: 'History' }).click();
  await expect(page).toHaveURL(/\/obs\/history/);
  await expect(page.locator('body')).toContainText('Equity history');

  await page.getByRole('link', { name: 'Forecast' }).click();
  await expect(page).toHaveURL(/\/obs\/forecast/);
  await expect(page.locator('body')).toContainText('Demo headline');
  await expect(page.locator('body')).toContainText('FRESH');

  await page.getByRole('link', { name: 'Logs' }).click();
  await expect(page).toHaveURL(/\/obs\/logs/);
  await expect(page.locator('pre.log')).toContainText('INFO webdemo started');

  await page.getByRole('link', { name: 'Agent' }).click();
  await expect(page).toHaveURL(/\/obs\/agent/);
  await expect(page.locator('body')).toContainText('Agent timeline');
  await expect(page.locator('body')).toContainText('started bot bot-1');

  await page.getByRole('link', { name: 'Alerts' }).click();
  await expect(page).toHaveURL(/\/obs\/alerts/);
  await expect(page.locator('body')).toContainText('DRIFT WARN'.replace('DRIFT WARN', 'reconcile_drift'));
});

test('websocket shows live status and reconnects', async ({ page }) => {
  await page.goto('/');
  const wsStatus = page.locator('#ws-status');
  await expect(wsStatus).toContainText('live');
  await page.evaluate(() => (window as any).__gullveig.reconnect());
  await page.waitForFunction(() => (window as any).__gullveig.wsState() !== '● live', null, { timeout: 2000 }).catch(() => {});
  await expect(wsStatus).toContainText('live', { timeout: 8000 });
});

test('token query exchanges to cookie and pages work without token', async ({ page, request }) => {
  const resp = await request.get('http://127.0.0.1:18081/metrics');
  expect(resp.status()).toBe(401);

  await page.goto('http://127.0.0.1:18081/?token=secret');
  await expect(page).toHaveURL('http://127.0.0.1:18081/');
  await expect(page).toHaveTitle(/Gullveig/);
  await expect(page.locator('#obs-status')).toContainText('Daemon OK');
  await page.getByRole('link', { name: 'Markets' }).click();
  await expect(page).toHaveURL(/\/markets/);
  await expect(page.locator('table')).toContainText('ETHUSDT');
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.locator('body')).toContainText('Risk limits');
});
