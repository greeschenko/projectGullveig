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

  // Cancel removes the action buttons (status becomes cancelled).
  page.once('dialog', (d) => d.accept());
  await extra.locator('.js-cancel-watch').click();
  await expect(extra).toContainText('Cancelled', { timeout: 10_000 });
  await expect(extra.locator('.js-start-watch')).toHaveCount(0);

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
});
