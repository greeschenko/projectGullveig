import { test, expect } from '@playwright/test';

test('desktop overview uses two columns with waiting and results in the sidebar', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto('/');

  await expect(page.locator('.overview-grid')).toBeVisible();
  await expect(page.locator('.overview-main #market')).toBeVisible();
  await expect(page.locator('.overview-side #opportunities')).toBeVisible();
  await expect(page.locator('.overview-side #results')).toBeVisible();

  const boxes = await page.evaluate(() => {
    const main = document.querySelector('.overview-main')!.getBoundingClientRect();
    const side = document.querySelector('.overview-side')!.getBoundingClientRect();
    const style = getComputedStyle(document.querySelector('.overview-grid')!);
    return {
      mainX: main.x, mainW: main.width, sideX: side.x, sideW: side.width,
      columns: style.gridTemplateColumns,
    };
  });
  expect(boxes.sideX).toBeGreaterThan(boxes.mainX + boxes.mainW);
  expect(boxes.sideW).toBeGreaterThanOrEqual(280);
  const leftShare = boxes.mainW / (boxes.mainW + boxes.sideW);
  expect(leftShare).toBeGreaterThan(0.72);
  expect(leftShare).toBeLessThan(0.86);

  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(async () => page.evaluate(() => {
    const grid = document.querySelector('.overview-grid')!;
    const cols = getComputedStyle(grid).gridTemplateColumns.split(/\s+/).filter(Boolean);
    return cols.length;
  })).toBe(1);
  const mobileBoxes = await page.evaluate(() => {
    const main = document.querySelector('.overview-main')!.getBoundingClientRect();
    const side = document.querySelector('.overview-side')!.getBoundingClientRect();
    return { mainX: main.x, sideX: side.x, mainBottom: main.bottom, sideTop: side.top };
  });
  expect(Math.abs(mobileBoxes.mainX - mobileBoxes.sideX)).toBeLessThan(2);
  expect(mobileBoxes.sideTop).toBeGreaterThanOrEqual(mobileBoxes.mainBottom - 1);
});

test('scheduled review appears in shared chat session with model and can be stopped', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto('/');
  await page.locator('#chat-toggle').click();
  await expect(page.locator('#chat-status')).toHaveText('ready', { timeout: 10_000 });
  await expect(page.locator('#chat-current-model')).toContainText('Demo Model');
  const sessionTitle = await page.locator('#chat-panel').getAttribute('title');
  expect(sessionTitle).toContain('session: demo-session');

  // Trigger a review (as the Review now button does): it must stream into the
  // chat as a review card with source, model, session and Stop analysis control.
  await page.evaluate(async () => {
    const res = await fetch('/api/agent/review/run', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' }, body: '{}',
    });
    if (!res.ok) throw new Error('review run HTTP ' + res.status);
  });
  const reviewCard = page.locator('#chat-messages .chat-msg.review-event').last();
  await expect(reviewCard).toBeVisible({ timeout: 10_000 });
  await expect(reviewCard).toContainText('Manual review');
  await expect(reviewCard).toContainText('review now');
  await expect(reviewCard).toContainText('Demo Model');
  await expect(reviewCard).toContainText('demo-session');
  await expect(page.locator('#chat-run-banner')).toBeVisible();
  await expect(page.locator('#chat-run-banner')).toContainText('Demo Model');
  await expect(page.locator('#chat-banner-stop')).toBeEnabled();
  await expect(page.locator('#chat-stop')).toBeEnabled();
  await expect(page.locator('#chat-input')).toBeDisabled();

  await page.locator('#chat-banner-stop').click();
  await expect(reviewCard.locator('.chat-review-status')).toHaveText('stopped', { timeout: 10_000 });
  await expect(page.locator('#chat-messages .chat-msg.assistant').last()).toContainText('Stopped by user');
  await expect(page.locator('#chat-input')).toBeEnabled({ timeout: 10_000 });
  await expect(page.locator('#review-status')).toContainText('stopped by user', { timeout: 10_000 });
  await expect(page.locator('#review-status')).toContainText('Demo Model');

  // Reload: history keeps the scheduled review label, model and session, and
  // never exposes the raw autonomous prompt as a "You" message.
  await page.reload();
  await expect(page.locator('#chat-panel')).toBeVisible({ timeout: 10_000 });
  await expect(page.locator('#chat-messages .chat-msg.review-event').last()).toContainText('Manual review', { timeout: 10_000 });
  await expect(page.locator('#chat-messages .chat-msg.review-event').last()).toContainText('Demo Model');
  await expect(page.locator('#chat-messages .chat-msg.review-event').last()).toContainText('stopped');
  await expect(page.locator('#chat-messages')).not.toContainText('[SCHEDULED AGENT REVIEW');
  await expect(page.locator('#chat-status')).toHaveText('ready');

  // Switch model; a manual prompt uses the new model and can also be stopped.
  await page.locator('#chat-model').selectOption({ label: 'Demo Pro' });
  await expect(page.locator('#chat-current-model')).toContainText('Demo Pro');
  await page.fill('#chat-input', 'please run a long analysis');
  await page.locator('#chat-send').click();
  await expect(page.locator('#chat-stop')).toBeEnabled({ timeout: 10_000 });
  await expect(page.locator('#chat-messages .chat-msg.assistant').last().locator('.chat-model-tag')).toContainText('Demo Pro');
  await page.locator('#chat-stop').click();
  await expect(page.locator('#chat-messages .chat-msg.assistant').last()).toContainText('Stopped by user', { timeout: 10_000 });
  await expect(page.locator('#chat-messages .chat-msg.assistant').last().locator('.chat-model-tag')).toContainText('Demo Pro');
  await expect(page.locator('#chat-messages .chat-msg.assistant').last()).not.toContainText('Demo Model');
  await expect(page.locator('#chat-input')).toBeEnabled({ timeout: 10_000 });

  const runs = await page.evaluate(async () => {
    const res = await fetch('/api/chat/runs');
    return res.json();
  });
  const history = runs.runs || [];
  expect(history.length).toBeGreaterThanOrEqual(2);
  for (const run of history) {
    expect(run.session_id).toBe('demo-session');
  }
  const reviews = history.filter((r: any) => r.source === 'manual_review');
  const manual = history.filter((r: any) => r.source === 'user');
  expect(reviews.some((r: any) => r.model_name === 'Demo Model' && r.status === 'stopped')).toBe(true);
  expect(manual.some((r: any) => r.model_name === 'Demo Pro' && r.status === 'stopped')).toBe(true);
});
