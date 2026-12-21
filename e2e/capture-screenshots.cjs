// Generates README screenshots from the offline webdemo (rich demo mode).
// Run via scripts/screenshots.sh or: SHOT_URL=http://127.0.0.1:18095 node e2e/capture-screenshots.cjs
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const base = process.env.SHOT_URL || 'http://127.0.0.1:18095';
const token = process.env.SHOT_TOKEN || 'shots';
const outDir = process.argv[2] || path.resolve(__dirname, '../docs/screenshots');

async function login(page) {
  await page.goto(`${base}/?token=${encodeURIComponent(token)}`);
  await page.waitForFunction(() => !location.search.includes('token'));
}

(async () => {
  fs.mkdirSync(outDir, { recursive: true });
  const browser = await chromium.launch({ headless: true });
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
    deviceScaleFactor: 1,
    colorScheme: 'dark',
    reducedMotion: 'reduce',
  });
  const page = await context.newPage();
  await login(page);

  // Seed two live-looking demo bots (ETH grid + BTC guarded grid).
  const created = await page.evaluate(async () => {
    const post = async (body) => {
      const res = await fetch('/api/bots', {
        method: 'POST', credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      });
      return { status: res.status, body: await res.json() };
    };
    const a = await post({
      symbol: 'ETHUSDT', strategy: 'grid', budgetQuote: 500, budgetBase: 0.2,
      startPrice: 1990, intervalSeconds: 2,
      params: {
        priceRange: 120, gridSize: 12, tradeAmount: 0.02,
        maxLossPct: 10, maxShifts: 10, minShiftInterval: 60,
        pauseDuration: 900, priceChangeThreshold: 0.003, shiftThresholdMultiplier: 3,
      },
    });
    const b = await post({
      symbol: 'BTCUSDT', strategy: 'grid_guarded', budgetQuote: 300, budgetBase: 0.05,
      startPrice: 40000, intervalSeconds: 3600,
      params: {
        priceRange: 2000, gridSize: 10, tradeAmount: 0.001,
        lookback: 20, maxTrendPct: 2, maxVolPct: 0.5,
        maxLossPct: 10, maxShifts: 10,
      },
    });
    return { a, b };
  });
  if (created.a.status >= 300 || created.b.status >= 300) {
    throw new Error('failed to start demo bots: ' + JSON.stringify(created));
  }
  // Let the ETH bot tick once so totals/order state are populated, then
  // refresh the overview partial immediately (HTMX polls every 5s).
  await page.waitForTimeout(3200);
  await page.evaluate(() => window.__overview && window.__overview.refresh());
  await page.waitForSelector('.bot-card', { timeout: 10000 });
  await page.waitForSelector('#chart canvas', { timeout: 10000 });
  await page.waitForTimeout(900);
  await page.screenshot({ path: path.join(outDir, 'overview.png'), fullPage: true });
  console.log('captured overview.png');

  // Start wizard with advanced settings and protection fields open.
  await page.locator('.js-start-bot').first().click();
  await page.locator('#start-wizard details.expert summary').click();
  await page.waitForTimeout(300);
  await page.screenshot({ path: path.join(outDir, 'wizard.png') });
  await page.locator('.js-close-wizard').first().click();
  console.log('captured wizard.png');

  // Bot detail page with Protection card, equity chart and trade log.
  await page.goto(`${base}/ui/bots/bot-1`);
  await page.waitForSelector('#bot-live');
  await page.waitForTimeout(1600);
  await page.screenshot({ path: path.join(outDir, 'bot-detail.png'), fullPage: true });
  console.log('captured bot-detail.png');

  // Chat panel with context summary, quick prompts and inline tool segments.
  await page.goto(`${base}/`);
  await page.waitForSelector('#chart canvas', { timeout: 10000 });
  await page.locator('#chat-toggle').click();
  await page.waitForFunction(() => document.getElementById('chat-status')?.textContent === 'ready', null, { timeout: 10000 });
  await page.locator('#chat-quick button', { hasText: 'Status now' }).click();
  await page.waitForFunction(() => {
    const nodes = document.querySelectorAll('#chat-messages .chat-msg.assistant');
    if (!nodes.length) return false;
    return nodes[nodes.length - 1].textContent.includes('tool card works');
  }, null, { timeout: 10000 });
  await page.waitForTimeout(600);
  await page.screenshot({ path: path.join(outDir, 'chat.png') });
  console.log('captured chat.png');

  // Agent timeline / observability page (close the chat panel first).
  await page.locator('#chat-close').click();
  await page.goto(`${base}/obs/agent`);
  await page.waitForTimeout(500);
  await page.screenshot({ path: path.join(outDir, 'agent-timeline.png'), fullPage: true });
  console.log('captured agent-timeline.png');

  // Mobile overview.
  const mobile = await browser.newContext({
    viewport: { width: 390, height: 844 },
    deviceScaleFactor: 1,
    colorScheme: 'dark',
    reducedMotion: 'reduce',
  });
  const mp = await mobile.newPage();
  await login(mp);
  await mp.waitForSelector('.bot-card', { timeout: 10000 });
  await mp.waitForSelector('#chart canvas', { timeout: 10000 });
  await mp.waitForTimeout(1000);
  await mp.screenshot({ path: path.join(outDir, 'overview-mobile.png') });
  await mobile.close();
  console.log('captured overview-mobile.png');

  await browser.close();
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
