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

  // Modern chat chrome: avatars, timestamps, bubbles and copyable code blocks.
  await expect(page.locator('#chat-messages .chat-avatar').first()).toBeVisible();
  await expect(page.locator('#chat-messages .chat-time').first()).not.toHaveText('');
  await expect(page.locator('#chat-messages .chat-bubble').first()).toBeVisible();
  await expect(page.locator('#chat-messages .code-copy').first()).toBeVisible();
  await expect(page.locator('#chat-form .chat-composer')).toBeVisible();
  await expect(page.locator('#chat-latest')).toBeHidden();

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

test('chat opens on the newest message and shows Latest button when scrolled up', async ({ page }) => {
  await page.goto('/');
  await page.locator('#chat-toggle').click();
  await expect(page.locator('#chat-status')).toHaveText('ready', { timeout: 10000 });
  const msgs = page.locator('#chat-messages');
  for (let i = 1; i <= 5; i++) {
    await page.fill('#chat-input', 'message ' + i + ' ' + 'lorem ipsum '.repeat(7));
    await page.click('#chat-send');
    await expect(page.locator('#chat-messages .chat-msg.assistant').last()).toContainText('message ' + i, { timeout: 10000 });
    await expect(page.locator('#chat-send')).toBeEnabled({ timeout: 10000 });
  }
  const bottom = await msgs.evaluate((el) => ({ gap: el.scrollHeight - el.scrollTop - el.clientHeight, overflow: el.scrollHeight > el.clientHeight }));
  expect(bottom.overflow).toBe(true);
  expect(bottom.gap).toBeLessThan(80);
  await expect(page.locator('#chat-latest')).toBeHidden();

  // Scrolling up stops auto-follow and reveals the Latest button.
  await msgs.evaluate((el) => { el.scrollTop = 0; el.dispatchEvent(new Event('scroll')); });
  await expect(page.locator('#chat-latest')).toBeVisible();
  await page.locator('#chat-latest').click();
  await expect(page.locator('#chat-latest')).toBeHidden();
  await expect.poll(() => msgs.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(80);

  // Reopening after closing still jumps to the newest message.
  await page.locator('#chat-close').click();
  await expect(page.locator('#chat-panel')).toBeHidden();
  await page.locator('#chat-toggle').click();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect.poll(() => msgs.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(80);

  // Reload keeps the panel open and starts at the newest message.
  await page.reload();
  await expect(page.locator('#chat-panel')).toBeVisible();
  await expect(page.locator('#chat-messages .chat-msg.assistant').last()).toContainText('message 5', { timeout: 10000 });
  await expect.poll(() => msgs.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThan(80);
  await expect(page.locator('#chat-latest')).toBeHidden();
});

test('start wizard exposes strategy presets', async ({ page }) => {
  await page.goto('/');
  await page.locator('.js-start-bot').first().click();
  await expect(page.locator('#start-wizard')).toBeVisible();
  await expect(page.locator('#preset-grid .preset')).toHaveCount(4);
  await page.locator('#start-wizard details.expert summary').click();
  await expect(page.locator('label.w-protect').first()).toBeVisible();
  await expect(page.locator('#w-maxLoss')).toHaveValue('300');
  await expect(page.locator('#w-maxShifts')).toHaveValue('10');
  await expect(page.locator('#w-priceChangeThresholdPct')).toHaveValue('0.30');
  await page.locator('#preset-grid .preset[data-preset="dca"]').click();
  await expect(page.locator('#wizard-strategy')).toHaveValue('dca');
  await expect(page.locator('label.w-dca').first()).toBeVisible();
  await expect(page.locator('label.w-grid').first()).toBeHidden();
  await expect(page.locator('label.w-protect').first()).toBeHidden();
  await page.locator('#preset-grid .preset[data-preset="grid_guarded"]').click();
  await expect(page.locator('label.w-guard').first()).toBeVisible();
  await expect(page.locator('label.w-protect').first()).toBeVisible();
  await page.locator('#preset-grid .preset[data-preset="momentum"]').click();
  await expect(page.locator('label.w-mom').first()).toBeVisible();
  await page.locator('.js-close-wizard').first().click();
  await expect(page.locator('#start-wizard')).toBeHidden();
});
