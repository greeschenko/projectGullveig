import { test, expect } from '@playwright/test';

test('your results shows USDT portfolio statistics, period changes and baseline controls', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto('/');

  await expect(page.locator('#res-equity')).toContainText('USDT', { timeout: 10_000 });
  await expect(page.locator('#res-equity')).not.toHaveText('—');
  await expect(page.locator('#res-total')).toContainText('+1500.00 USDT', { timeout: 10_000 });
  await expect(page.locator('#res-return')).toContainText('+');
  await expect(page.locator('#res-baseline')).toContainText('Started');
  await expect(page.locator('#res-period-change')).toContainText('Since start:');
  await expect(page.locator('#res-sparkline svg')).toBeVisible();

  // Period selector updates the period delta.
  await page.locator('#res-periods button[data-period="7d"]').click();
  await expect(page.locator('#res-periods button[data-period="7d"]')).toHaveClass(/active/);
  await expect(page.locator('#res-period-change')).toContainText('7 days:');
  await page.locator('#res-periods button[data-period="24h"]').click();
  await expect(page.locator('#res-period-change')).toContainText('24h:');
  await page.locator('#res-periods button[data-period="all"]').click();
  await expect(page.locator('#res-period-change')).toContainText('Since start:');

  // Details expose USDT breakdown, peak/drawdown and baseline controls.
  await page.locator('#results details.expert summary').click();
  await expect(page.locator('#res-initial')).toContainText('308500.00');
  await expect(page.locator('#res-cash')).toContainText('100000.00');
  await expect(page.locator('#res-assets')).toContainText('210000.00');
  await expect(page.locator('#res-peak')).toContainText('310');
  await expect(page.locator('#res-drawdown')).toContainText('(');
  await expect(page.locator('#res-maxdd')).toContainText('(');

  // Manual baseline: 310000 current - 300000 start = +10000 USDT.
  await page.locator('#res-baseline-input').fill('300000');
  page.once('dialog', (d) => d.accept());
  await page.locator('#res-baseline-save').click();
  await expect(page.locator('#res-total')).toContainText('+10000.00 USDT', { timeout: 10_000 });
  await expect(page.locator('#res-initial')).toContainText('300000.00');

  // Rebase to current value: total PnL becomes ~0.
  page.once('dialog', (d) => d.accept());
  await page.locator('#res-baseline-rebase').click();
  await expect(page.locator('#res-total')).toContainText('0.00 USDT', { timeout: 10_000 });
  await expect(page.locator('#res-baseline')).toContainText('(rebased)');

  // History page renders the account-level USDT portfolio chart with baseline.
  await page.goto('/obs/history');
  await expect(page.getByRole('heading', { name: 'Portfolio value (USDT)' })).toBeVisible();
  await expect(page.locator('#portfolio-history-summary')).toContainText('Value now:', { timeout: 10_000 });
  await expect(page.locator('#portfolio-history-summary')).toContainText('USDT');
  await expect(page.locator('#portfolio-history-summary')).toContainText('peak:');
  await expect(page.locator('#portfolio-history-chart canvas')).toBeVisible({ timeout: 10_000 });
  await page.locator('#portfolio-history-periods button[data-period="7d"]').click();
  await expect(page.locator('#portfolio-history-summary')).toContainText('7d:', { timeout: 10_000 });
  await expect(page.getByRole('heading', { name: 'Equity history (aggregated)' })).toBeVisible();
});
