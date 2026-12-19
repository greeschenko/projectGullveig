import { test, expect } from '@playwright/test';

test('embedded chat streams reply with tool cards and keeps history', async ({ page }) => {
  await page.goto('/');
  await page.locator('#chat-toggle').click();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect(page.locator('#chat-status')).toHaveText('ready', { timeout: 10000 });
  await page.fill('#chat-input', 'hello agent');
  await page.click('#chat-send');
  await expect(page.locator('#chat-messages')).toContainText('Demo reply: hello agent', { timeout: 10000 });
  await expect(page.locator('#chat-messages .chat-tool')).toContainText('get_status');
  await expect(page.locator('#chat-messages .chat-tool')).toContainText('done');

  // Reload: panel state + history restored from bootstrap.
  await page.reload();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect(page.locator('#chat-messages')).toContainText('Demo reply: hello agent', { timeout: 10000 });
});

test('strategy selector exposes new strategy types', async ({ page }) => {
  await page.goto('/');
  const sel = page.locator('#strategy-select');
  await expect(sel.locator('option')).toHaveCount(4);
  await sel.selectOption('dca');
  await expect(page.locator('input[name="buyQuote"]')).toBeVisible();
  await sel.selectOption('momentum');
  await expect(page.locator('input[name="fastTicks"]')).toBeVisible();
  await sel.selectOption('grid_guarded');
  await expect(page.locator('input[name="maxTrendPct"]')).toBeVisible();
});
