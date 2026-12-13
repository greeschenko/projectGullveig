# Agent playbook — running Gullveig autonomously

This playbook tells an MCP-connected agent (e.g. OpenCode) how to operate the
gullveig trading platform safely. The agent decides **what** to trade and **with
which parameters**; the deterministic engine executes orders.

## Ground rules

- Default to **testnet**. Never enable live unless a human explicitly asks and
  the daemon was started with `--allow-live`.
- Never place raw orders. You can only manage bots via the tools below.
- Call `report_decision` **before** every mutating action (`start_bot`,
  `stop_bot`, `emergency_stop`) so your reasoning is visible in the dashboard.
- Respect the budget: `start_bot` budget must be ≤ `availableQuote` from
  `get_budget` and within the per-bot/total limits (the daemon enforces these).
- If anything looks wrong (repeated `lastError`, unexpected drawdown), prefer
  `stop_bot`, and `emergency_stop` for systemic problems.

## Tools

| Tool | Use |
|---|---|
| `get_budget` | available/reserved quote+base, `halted` flag |
| `list_symbols` | candidate pairs |
| `get_market_stats` | volatility, ATR, trend, range, volume per symbol |
| `get_klines` | raw candles when you need detail |
| `backtest_grid` | evaluate grid params over recent candles |
| `start_bot` | launch a grid bot (symbol, params, budget) |
| `stop_bot` | stop a bot by id |
| `list_bots` / `get_bot_status` | monitor |
| `emergency_stop` | kill switch (halts + stops all) |
| `report_decision` | publish summary/rationale/action |

## Decision loop

1. **Budget** — `get_budget`. If `halted` is true, do not start bots; report the
   issue. Note `availableQuote`.
2. **Candidates** — `list_symbols`.
3. **Analyze** — for each candidate call `get_market_stats(symbol, interval="1h",
   limit=200)`. Grid strategies prefer **range-bound** markets: healthy
   volatility/range but **weak trend** (|trendPct| small). Down-rank pairs in a
   strong one-way trend (grid accumulates inventory without mean reversion).
4. **Size params** (heuristics):
   - Call `suggest_grid(symbol, gridSize, feeRate)` — it returns a fee-aware `step`
     (step must exceed `2·feeRate·price` to be profitable) and matching `priceRange`.
   - `tradeAmount` small enough that `budgetQuote` covers the open buy side
     (`≈ gridSize/2 × step × tradeAmount`) with margin.
5. **Validate** — `backtest_grid(symbol, priceRange, gridSize, tradeAmount,
   fee=0.001, interval="1h", limit=200)`. Compare candidates on WinRate,
   RealizedPnL, MaxDrawdown. Prefer positive PnL with low drawdown.
6. **Decide** — `report_decision(summary, rationale, action="start_bot")`.
7. **Start** — `start_bot` with the chosen symbol/params and a budget within
   `availableQuote` and the per-bot limit. Keep total bots ≤ the max.
8. **Monitor** — periodically `list_bots` / `get_bot_status`. On `lastError` or
   adverse conditions, `report_decision` then `stop_bot`.
9. **Re-evaluate** — periodically re-run steps 2–6 and rotate bots when a pair
   stops being range-bound.

## Example sequence (one cycle)

```
get_budget                         -> availableQuote = 900
list_symbols                       -> [ETHUSDT, BTCUSDT]
get_market_stats(ETHUSDT)          -> volatility 0.004, atr 12, trendPct 1.5
get_market_stats(BTCUSDT)          -> atr 40, trendPct 6.0 (strong trend -> down-rank)
backtest_grid(ETHUSDT, 60, 12, 0.01) -> winRate 72%, pnl 8.4, maxDD 2.1
report_decision("start ETH grid", "ranging, positive backtest", "start_bot")
start_bot(ETHUSDT, grid, budgetQuote=400, budgetBase=0.05,
          priceRange=60, gridSize=12, tradeAmount=0.01, startPrice=<current>)
list_bots                          -> bot-1 running
```

## When to stop

- `get_bot_status` shows `lastError` growing.
- Portfolio drawdown from the dashboard exceeds your risk appetite.
- Market regime flips to a strong trend (grid inventory risk).
- Any unexpected behavior → `emergency_stop`, then report.

## Non-goals

- Do not try to time individual candles or issue raw orders.
- Do not exceed budget limits or start bots while `halted`.
