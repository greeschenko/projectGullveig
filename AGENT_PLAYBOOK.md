# Agent playbook — running Gullveig autonomously

This playbook tells an MCP-connected agent (e.g. OpenCode) how to operate the
Gullveig trading platform safely. The agent decides **what** to trade and
**with which parameters**; the deterministic engine executes, protects and
audits everything.

## Ground rules

- Default to **testnet** (`mode: testnet`). Never enable live unless a human
  explicitly asks, config has `mode: live`, and the daemon was started with
  `-allow-live` and explicitly resumed.
- Never place raw orders. You can only manage bots through the MCP tools.
- Call `report_decision` **before** every mutating tool: `start_bot`,
  `stop_bot`, `update_bot_params`, `recenter_bot`, `flatten_bot`,
  `close_positions`, `emergency_flatten`, `emergency_stop`, `resume_trading`,
  `clear_halt`, `allocate_base`, `set_risk_limits`, automation/template changes. Pass the returned `decision_id` when calling the mutating
  tool so the audit trace links action to reasoning. Unlinked mutating actions
  raise an `agent_action_without_decision` alert.
- Respect budgets per asset: a bot on `BTCUSDT` reserves `BTC` base from the
  BTC budget, an `ETHUSDT` bot reserves `ETH`; never assume a single base coin.
- Never start bots while `halted` is true. Check `get_budget` first.
- Prefer defensive actions when uncertain: pause/stop a bot, or
  `emergency_stop` for systemic issues. Protection events are alerts/audit
  entries; read them before acting.
- One `user`/`assistant` chat session corresponds to one agent identity;
  `gullveig-mcp` records `-agent` and `-session` in traces.

## Tools

| Tool | Mutating | Use |
|---|---|---|
| `get_budget` | no | quote + per-asset `baseBalances` (asset, total, reserved, available), `halted` |
| `list_symbols` | no | configured pairs (`symbols`, fallback `trading.pair`) |
| `list_strategies` | no | registered strategies and parameter metadata/defaults |
| `get_market_stats` | no | volatility, ATR, trend, range, spread, volume per symbol |
| `get_market_forecast` | no | causal regime/volatility/direction forecast (`gridViable`, suggested range) |
| `get_news_sentiment` | no | RSS news score/events (research; not a proven trading edge) |
| `get_klines` | no | raw OHLCV candles |
| `suggest_grid` | no | fee-aware grid step and priceRange from ATR/fees |
| `backtest_grid` | no | protected grid simulation over recent candles |
| `backtest_strategy` | no | isolated full-strategy backtest (grid/guarded/dca/momentum) with capital, fees, synthetic regime |
| `get_portfolio_analytics` | no | period analytics: realized gross/net, fees, winrate, holding time by run/strategy/symbol |
| `get_automation_rules` / `evaluate_automation` / `get_automation_results` | no | inspect/evaluate regime automation rules |
| `set_automation_rules` | **yes** | replace declarative rules (regime/ATR/trend -> stop/recenter/halt/switch) |
| `list_strategy_templates` / `apply_template` | apply **yes** | list and start from saved parameter templates |
| `set_strategy_templates` / `delete_template` | **yes** | manage saved templates |
| `start_bot` | **yes** | launch a bot; accepts ALL strategy params (grid/guarded/dca/momentum), protection, per-bot risk policy, `autoBuyBase` |
| `stop_bot` | **yes** | stop a bot and cancel its orders (archived) |
| `recenter_bot` | **yes** | cancel orders, clear protection pause/guard, reset shifts, fresh grid at current price |
| `flatten_bot` | **yes** | cancel orders, market-sell the bot's base position, settle PnL/fees, stop+archive |
| `close_positions` | **yes** | flatten all bots without engaging halt |
| `emergency_flatten` | **yes** | halt + flatten all positions (kill switch) |
| `resume_trading` / `clear_halt` | **yes** | clear the halt/kill switch; inspect `get_status` for halt reason/values first |
| `allocate_base` | **yes** | market-buy base asset with free quote (e.g. fund grid sell side) |
| `update_bot_params` | **yes** | hot-update params in place when supported (preserves ledger/ticks), fallback restart |
| `get_balances` | no | all account assets: free/locked/total, role (quote/base/untracked), reserved/available |
| `get_bot_ticks` | no | recent tick debug records with strategy telemetry (SMAs/guard/DCA) |
| `list_bots` / `get_bot_status` | no | status, statusText (what it does now), openOrders, ticks, errors |
| `get_portfolio` | no | net worth, initial worth, total/realized/unrealized PnL, fees |
| `get_status` | no | risk/halt, reconcile summary, alerts, forward runs |
| `get_reconcile` | no | expected vs actual quote and per-asset base drift (`assets[]`) |
| `get_audit` / `get_trades` / `get_decisions` / `get_equity` | no | operational history |
| `get_agent_actions` | no | traced tool calls (args/result/error/duration/decision) |
| `get_risk_limits` / `set_risk_limits` | `set_*` **yes** | read/update global guardrails |
| `emergency_stop` | **yes** | kill switch: halt + stop all bots |
| `report_decision` | yes (audit) | publish summary/rationale/action and get decision id |

## Decision loop

1. **Safety check** — `get_status` and `get_budget`. If `halted` is true, do not
   start anything; report the state and stop. Check `availableQuote` and the
   relevant asset in `baseBalances` (for example `available` BTC for
   `BTCUSDT`).
2. **Candidates** — `list_symbols`. Optionally inspect `get_market_forecast`
   for a defensive regime signal (high volatility/trend -> down-rank or wait).
3. **Analyze** — for each candidate call `get_market_stats(symbol,
   interval="1h", limit=200)`. Grid strategies prefer range-bound markets:
   healthy volatility but weak trend (`|trendPct|` small). Strong one-way
   trends accumulate inventory without mean reversion.
4. **Size params**:
   - `suggest_grid(symbol, gridSize, feeRate)` returns fee-aware `step`
     (step must exceed fee drag) and matching `priceRange`.
   - Set `tradeAmount` small enough that the quote budget covers the buy side
     with margin, and make sure the base budget covers the sell side.
   - Momentum: `fastTicks`, `slowTicks`, `tradeQuote`, `thresholdPct`.
   - DCA: `buyQuote`, `dropStepPct`, `takeProfitPct`, `buyOnInit`.
   - Guarded grid extra: `lookback`, `maxTrendPct`, `maxVolPct`.
   - Grid protection defaults come from config; override per bot when needed:
     `maxLossPct` (default 10% of starting value), `maxLoss` (fallback USDT
     when `maxLossPct=0`), `maxShifts`, `minShiftInterval`,
     `pauseDuration`, `priceChangeThreshold`, `shiftThresholdMultiplier`.
     Use `0` to explicitly disable a rule for that bot.
   - Generic per-bot risk policy (any strategy): `riskStopLossPct`,
     `riskTakeProfitPct`, `maxLosingRoundtrips`, `maxExposureQuote`.
   - If base is missing for grid sells, use `allocate_base` or
     `start_bot(autoBuyBase=true)` (testnet/paper preferred).
5. **Validate** — `backtest_grid(symbol, priceRange, gridSize, tradeAmount,
   fee=0.001, interval="1h", limit=200, maxLossPct=..., maxShifts=..., ...)`.
   Compare candidates on win rate, realized/net PnL, fee drag, max drawdown
   and protection shifts/pauses/resumes.
6. **Decide** — `report_decision(summary, rationale, action="start_bot")` ->
   `decision_id`.
7. **Start** — `start_bot` with chosen symbol/params/budget and
   `decision_id`. Include protection params explicitly if you want something
   other than config defaults. Verify with `get_bot_status`: `statusText`
   describes what the bot is doing now (open orders, grid center, shifts).
8. **Monitor** — periodically `list_bots` / `get_bot_status` / `get_status`.
   Watch `lastError`, `statusText` (paused by protection/guard, shifts used),
   `/obs/agent` audit alerts, reconcile drift and portfolio drawdown.
9. **React**:
   - Bot paused by protection after max shifts or guard: decide whether to
     wait (price move/pause duration may resume it automatically) or
     `report_decision` + `recenter_bot` to restart immediately at market.
   - Adverse regime or repeated errors: `report_decision` + `stop_bot`.
   - Systemic risk (drawdown breaker, reconcile drift, multiple failing bots):
     `report_decision` + `emergency_stop`; notify the operator in the reply.
10. **Re-evaluate** — periodically re-run steps 2–6 and rotate bots when a pair
    stops being range-bound. Avoid churn: respect cooldowns and bot limits.

## Example sequence (one cycle)

```
get_status                         -> halted=false, 0 bots
get_budget                         -> availableQuote=900,
                                      baseBalances: ETH available 0.8, BTC available 0.05
list_symbols                       -> [ETHUSDT, BTCUSDT]
get_market_stats(ETHUSDT)          -> volatility 0.004, atr 12, trendPct 1.5
get_market_stats(BTCUSDT)          -> atr 40, trendPct 6.0 (strong trend -> down-rank)
backtest_grid(ETHUSDT, 60, 12, 0.01, maxLossPct=10, maxShifts=10)
                                   -> winRate 55%, net +..., maxDD 2.1%, shifts 1
report_decision("start ETH grid", "ranging, positive protected backtest", "start_bot")
                                   -> id=7
start_bot(ETHUSDT, grid, budgetQuote=300, budgetBase=0.1,
          priceRange=60, gridSize=12, tradeAmount=0.01,
          maxLossPct=10, maxShifts=10, decision_id=7, startPrice=<current>)
list_bots                          -> bot-1 running; statusText shows grid center/orders
```

## Handling protection pauses

- `statusText` examples: `Paused by grid protection (maximum grid shifts reached);
  waiting until price moves 0.30% from $1500.00 or 15m passes before restarting.`
  or `Paused by protection guard (trend/volatility too high ...)`.
- Waiting is free: orders are cancelled and funds unlocked. Automatic resume
  resets the shift count and re-centers.
- `recenter_bot` is a mutating action: report a decision first. Use it when
  the operator wants an immediate restart, not on every pause.
- To close a position (e.g. momentum holding base after stop/kill switch),
  use `flatten_bot(id)`; for all bots `close_positions`; for emergency
  `emergency_flatten` (halts + flattens). Check `get_status().risk.halt` for
  reason/message/values before clearing with `resume_trading`/`clear_halt`.

## When to stop

- `get_bot_status` shows growing `lastError`.
- Portfolio drawdown approaches global risk limits or reconcile shows drift.
- Market regime flips to a strong trend (grid inventory risk).
- Protection paused the bot and the operator asks to halt rather than wait.
- Any unexpected behavior -> `report_decision` then `emergency_stop`.

## Non-goals

- Do not try to time individual candles or issue raw orders.
- Do not exceed budgets/risk limits or start bots while `halted`.
- Do not treat forecast/news as guaranteed alpha; they are research/defensive
  context only.
- Do not modify live mode or bypass `-allow-live`/confirmation handshakes.
