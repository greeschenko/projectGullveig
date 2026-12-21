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

test('chart window, padded auto-fit Y, zoom/pan and reset work', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('#chart canvas')).toBeVisible({ timeout: 10_000 });
  await expect(page.locator('#window-buttons button[data-window="100"]')).toHaveClass(/active/);
  await expect(page.locator('#chart-autofit')).toHaveClass(/active/);

  const initial = await page.evaluate(() => {
    const s = (window as any).__overview.chartState;
    const d = s.lastData;
    const values = [...d.ys, ...d.buys, ...d.sells].filter((v: any) => v !== null).map(Number);
    const lo = Math.min(...values), hi = Math.max(...values);
    return {
      bars: d.xs.length,
      view: { ...s.view },
      lo, hi,
      priceSpan: hi - lo,
      ySpan: s.view.yMax - s.view.yMin,
      zoomed: s.view.zoomed,
    };
  });
  expect(initial.bars).toBe(100);
  expect(initial.zoomed).toBe(false);
  // Y auto-fit pads the visible price range (not squashed, not enormous).
  expect(initial.view.yMin).toBeLessThan(initial.lo);
  expect(initial.view.yMax).toBeGreaterThan(initial.hi);
  expect(initial.ySpan).toBeGreaterThan(initial.priceSpan);
  expect(initial.ySpan).toBeLessThan(initial.priceSpan * 1.2);
  expect(initial.ySpan).toBeLessThan(80);
  const box = await page.locator('#chart canvas').boundingBox();
  expect(box!.height).toBeGreaterThanOrEqual(380);

  // Window selector changes the bar count (and resets to auto-fit).
  await page.locator('#window-buttons button[data-window="50"]').click();
  await expect.poll(() => page.evaluate(() => (window as any).__overview.chartState.lastData.xs.length)).toBe(50);
  await expect(page.locator('#window-buttons button[data-window="50"]')).toHaveClass(/active/);
  await page.locator('#window-buttons button[data-window="all"]').click();
  await expect.poll(() => page.evaluate(() => (window as any).__overview.chartState.lastData.xs.length)).toBe(500);

  // Wheel zooms time axis; Y auto-fits visible prices; button offers reset.
  await page.locator('#chart').scrollIntoViewIfNeeded();
  const over = page.locator('#chart .u-over');
  const overBox = (await over.boundingBox())!;
  await page.mouse.move(overBox.x + overBox.width * 0.6, overBox.y + overBox.height * 0.5);
  await page.mouse.wheel(0, -400);
  await expect.poll(() => page.evaluate(() => (window as any).__overview.chartState.view.zoomed)).toBe(true);
  await expect(page.locator('#chart-autofit')).not.toHaveClass(/active/);
  await expect(page.locator('#chart-autofit')).toContainText('Auto-fit ↺');
  const zoomed = await page.evaluate(() => {
    const s = (window as any).__overview.chartState;
    return { span: s.view.xMax - s.view.xMin, full: s.view.fullXMax - s.view.fullXMin };
  });
  expect(zoomed.span).toBeLessThan(zoomed.full);

  // Dragging pans the zoomed window.
  const beforePan = await page.evaluate(() => (window as any).__overview.chartState.view.xMin);
  await page.mouse.move(overBox.x + overBox.width * 0.5, overBox.y + overBox.height * 0.5);
  await page.mouse.down();
  await page.mouse.move(overBox.x + overBox.width * 0.35, overBox.y + overBox.height * 0.5, { steps: 4 });
  await page.mouse.up();
  const afterPan = await page.evaluate(() => (window as any).__overview.chartState.view.xMin);
  expect(afterPan).toBeGreaterThan(beforePan);

  // Auto-fit button restores the full window and padded Y range.
  await page.locator('#chart-autofit').click();
  await expect.poll(() => page.evaluate(() => (window as any).__overview.chartState.view.zoomed)).toBe(false);
  await expect(page.locator('#chart-autofit')).toHaveClass(/active/);
  await expect(page.locator('#chart-autofit')).toContainText('Auto-fit ✓');
  await expect(page.locator('#chat-latest')).toBeHidden();

  // Overlay toggles hide/show trade markers and open-order levels.
  await page.locator('#chart-show-trades').uncheck();
  await expect.poll(() => page.evaluate(() => {
    const s = (window as any).__overview.chartState;
    return s.lastData.buys.every((v: any) => v === null) && s.lastData.sells.every((v: any) => v === null);
  })).toBe(true);
  await page.locator('#chart-show-orders').uncheck();
  await expect.poll(() => page.evaluate(() => (window as any).__overview.chartState.lastData.orders.length)).toBe(0);
  await page.locator('#chart-show-trades').check();
  await page.locator('#chart-show-orders').check();
  await expect.poll(() => page.evaluate(() => new Set((window as any).__overview.chartState.lastData.buys).size)).toBeGreaterThan(1);
});

test('token query exchanges to cookie and pages work without token', async ({ page, request }) => {
  const resp = await request.get('http://127.0.0.1:18081/metrics');
  expect(resp.status()).toBe(401);

  await page.goto('http://127.0.0.1:18081/?token=secret');
  await expect(page).toHaveURL('http://127.0.0.1:18081/');
  await expect(page).toHaveTitle(/Gullveig/);
  await expect(page.locator('.mode-badges')).toContainText('TOKEN AUTH');
  await expect(page.locator('.big-metrics')).toContainText('Total PnL');
  await openPro(page);
  await page.getByRole('link', { name: 'Markets' }).click();
  await expect(page).toHaveURL(/\/markets/);
  await expect(page.locator('table')).toContainText('ETHUSDT');
  await openPro(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.locator('body')).toContainText('Risk limits');
});
