import { test, expect } from '@playwright/test';

test('waiting for opportunity shows watch plans, review controls and actions', async ({ page }) => {
  await page.goto('/');
  const panel = page.locator('#opportunities');
  await expect(panel).toBeVisible();
  await expect(panel).toContainText('Waiting for opportunity');
  await expect(panel.locator('.watch-item').first()).toContainText('ETHUSDT');
  await expect(panel.locator('.watch-item').first()).toContainText('Grid');
  await expect(panel.locator('.watch-item').first()).toContainText('Watching');
  await expect(panel.locator('.watch-item').first()).toContainText('Waiting for: Waiting for calm range conditions');
  await expect(page.locator('#review-next')).toContainText('Next assistant review:', { timeout: 10_000 });

  // Review now triggers a manual review and shows the result.
  await page.locator('#review-now').click();
  await expect(page.locator('#review-status')).toContainText('Decision: wait', { timeout: 10_000 });
  await expect(page.locator('#review-status')).toContainText('(done)');
  await expect(page.locator('#watch-log-list')).toContainText('review.', { timeout: 10_000 });

  // Create a plan through the API, then cancel and start it from the UI.
  const created = await page.evaluate(async () => {
    const res = await fetch('/api/watch-plans', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        symbol: 'BTCUSDT',
        strategy: 'dca',
        budgetQuote: 100,
        reason: 'Buy dips after a pullback',
        conditions: { regime: ['range'], minAtr: 5, confirmChecks: 2 },
        approvalMode: 'notify',
      }),
    });
    return res.json();
  });
  const planId = created.plan.id as string;
  expect(planId).toBeTruthy();

  const extra = page.locator(`.watch-item[data-plan-id="${planId}"]`);
  await expect(extra).toHaveCount(1, { timeout: 10_000 });

  // Cancel/close dismisses the tile from the active list and keeps history.
  page.once('dialog', (d) => d.accept());
  await extra.locator('.js-cancel-watch').click();
  await expect(extra).toHaveCount(0, { timeout: 10_000 });
  const closed = await page.evaluate(async (id) => {
    const res = await fetch('/api/watch-plans?includeDismissed=1');
    const data = await res.json();
    return (data.plans || []).find((p: any) => p.id === id);
  }, planId);
  expect(closed.status).toBe('cancelled');
  expect(closed.dismissedAt).toBeTruthy();

  // Start the seeded plan, verify the bot link, then stop all and resume.
  const seeded = page.locator('.watch-item', { hasText: 'ETHUSDT' }).first();
  await seeded.locator('.js-start-watch').click();
  await expect(seeded).toContainText('Bot started', { timeout: 10_000 });
  await expect(seeded.locator('a.btn-link')).toContainText('Open bot');

  page.once('dialog', (d) => d.accept());
  await page.locator('.js-stop-all').click();
  await expect(page.locator('.status-banner')).toContainText('Trading paused', { timeout: 10_000 });
  await page.locator('.js-resume').click();
  await expect(page.locator('.status-banner')).toContainText('No bots running', { timeout: 10_000 });

  // Stale started plan tile can be closed (bot already stopped); log records it.
  page.once('dialog', (d) => d.accept());
  await seeded.locator('.js-dismiss-watch').first().click();
  await expect(seeded).toHaveCount(0, { timeout: 10_000 });
  await expect(page.locator('#watch-log-list')).toContainText('watch.dismissed', { timeout: 10_000 });
});
