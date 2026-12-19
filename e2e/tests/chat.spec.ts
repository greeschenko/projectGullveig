import { test, expect } from '@playwright/test';

test('embedded chat streams reply with tool cards and keeps history', async ({ page }) => {
  await page.goto('/');
  await page.locator('#chat-toggle').click();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect(page.locator('#chat-status')).toHaveText('ready', { timeout: 10000 });
  await page.fill('#chat-input', 'hello agent');
  await page.click('#chat-send');
  await expect(page.locator('#chat-messages strong').first()).toContainText('Demo reply:', { timeout: 10000 });
  await expect(page.locator('#chat-messages code').first()).toContainText('hello agent');
  await expect(page.locator('#chat-messages pre')).toContainText('status = ok');
  await expect(page.locator('#chat-messages')).not.toContainText('**Demo reply:**');
  // 4 unique tool calls grouped into one compact run; duplicate c1 running updates deduped.
  const run = page.locator('#chat-messages .chat-msg.assistant details.tool-run').first();
  await expect(run.locator('summary')).toContainText('4 tool calls');
  await expect(run.locator('summary')).toContainText('1 ✗');
  await expect(run).toHaveAttribute('open', '');
  await expect(page.locator('#chat-messages .chat-tool')).toHaveCount(4);
  await expect(page.locator('#chat-messages .chat-tool[data-tool-id="c1"]')).toHaveCount(1);
  await expect(page.locator('#chat-messages .chat-tool[data-tool-id="c2"]')).toHaveClass(/error/);
  // Tools are inline between text segments, not appended at the end.
  const order = await page.evaluate(() => Array.from(document.querySelectorAll('#chat-messages .chat-msg.assistant:last-child .chat-segments > *')).map(el => el.className));
  expect(order[0]).toContain('chat-text');
  expect(order[1]).toContain('tool-run');
  expect(order[2]).toContain('chat-text');

  // Reload: panel state + history restored from bootstrap with same inline order.
  await page.reload();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect(page.locator('#chat-messages strong').first()).toContainText('Demo reply:', { timeout: 10000 });
  await expect(page.locator('#chat-messages')).not.toContainText('**Demo reply:**');
  await expect(page.locator('#chat-messages .chat-msg.assistant details.tool-run').first().locator('summary')).toContainText('4 tool calls');
  await expect(page.locator('#chat-messages .chat-tool')).toHaveCount(4);
  const order2 = await page.evaluate(() => Array.from(document.querySelectorAll('#chat-messages .chat-msg.assistant:last-child .chat-segments > *')).map(el => el.className));
  expect(order2[0]).toContain('chat-text');
  expect(order2[1]).toContain('tool-run');
  expect(order2[2]).toContain('chat-text');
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
