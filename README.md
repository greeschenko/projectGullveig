# projectGullveig

A self-hosted Binance Spot trading platform written in Go: a deterministic
multi-bot engine, a risk/protection layer, an English web UI for beginners, an
embedded OpenCode assistant over MCP, and causal backtesting/research tools.

A grid bot places a ladder of buy/sell limit orders around a center price.
When the market oscillates, fills are settled against an isolated per-bot
ledger and counter orders are placed on the opposite side. Grid protection
re-centers the ladder on large moves, shifts on drawdown, pauses when limits
are exhausted, and resumes when the market moves or the pause duration
elapses. The same engine powers the single-bot CLI, the daemon, the web UI,
the MCP agent tools and the backtester.

> Default mode is **testnet**. Live mode requires `mode: live` plus the
> `-allow-live` flag, and the daemon boots halted until an operator explicitly
> resumes trading.

## Screenshots

All screenshots are generated from the offline mock server (`cmd/webdemo
-screenshots`) with demo data — no real keys, balances or orders. Regenerate
them with `./scripts/screenshots.sh` (or `make screenshots`).

![Gullveig Overview](docs/screenshots/overview.png)

*Overview: plain status banner, big metrics, bot cards with plain-language
status, live chart with trade markers/order levels, results and recent
activity.*

<table>
<tr>
<td width="50%"><img src="docs/screenshots/wizard.png" alt="Start a bot wizard"><br><sub><b>Start wizard</b> — strategy presets, configured pairs, base-coin balance hint and protection settings.</sub></td>
<td width="50%"><img src="docs/screenshots/bot-detail.png" alt="Bot detail with Protection card"><br><sub><b>Bot detail</b> — structured Protection card, Recenter now, open orders, trade log, audit and equity chart.</sub></td>
</tr>
<tr>
<td width="50%"><img src="docs/screenshots/chat.png" alt="Embedded assistant chat"><br><sub><b>Assistant chat</b> — token-free live context, quick prompts, inline tool segments and Markdown code blocks.</sub></td>
<td width="50%"><img src="docs/screenshots/agent-timeline.png" alt="Agent timeline"><br><sub><b>Agent timeline</b> — decisions, traced MCP tool calls, audit events and trades in one view.</sub></td>
</tr>
</table>

<p align="center">
  <img src="docs/screenshots/overview-mobile.png" alt="Mobile overview" width="300">
  <br><sub><b>Mobile overview</b> — responsive layout for phones.</sub>
</p>

## Features

- **Strategies**: `grid`, `grid_guarded` (trend/volatility guard), `dca`
  (spot DCA + take-profit), `momentum` (spot long/flat SMA).
- **Agent/control completeness**: strategy params for all strategies in MCP
  (`momentum`, `dca`, `grid_guarded`), halt reason + `resume_trading` /
  `clear_halt`, whitelist validation, full account `get_balances`, flatten /
  close-positions / emergency-flatten, hot parameter updates without restart,
  per-bot risk policy (stop-loss/take-profit/max losing roundtrips/max
  exposure), tick debug log.
- **Waiting for opportunity**: persisted **watch plans** describe what to wait
  for (symbol, strategy, params, budgets, conditions with confirmation
  hysteresis/expiry, observer approval mode). The deterministic watcher is
  **observer/safety-only** — it evaluates conditions and finances every 30s
  without calling the AI and **never starts bots** (legacy `auto` approval is
  normalized to `agent_review`). A rare **agent review scheduler** (default
  every 15 minutes, minimum 5 minutes, max 96/day, plus watch-ready events with
  a minimum gap) asks the assistant for an explicit `report_decision` (even
  when the decision is `action="wait"`) and a concrete plan update. Plan tiles
  can be closed/dismissed; started plans whose bot stopped are marked `ended`,
  dismissed plans stay in history (`includeDismissed=1`), duplicate active
  plans per symbol+strategy are rejected, and every transition/progress/skip
  is recorded in a bounded structured watcher/scheduler log.
- **Portfolio statistics in USDT**: a persistent starting baseline
  (`portfolio_baseline`) is automatically captured from the first priced
  global-equity snapshot (or set manually/rebased from the UI/API/MCP).
  Account-level equity snapshots (`portfolio_equity`, sampled every minute or
  on >=0.5% moves, even with zero active bots) power current value,
  since-start and 24h/7d/30d PnL/return, peak/current/max drawdown, USDT cash &
  base-asset breakdown, and period trading summary (realized/fees/winrate).
- **Shared-session chat runs & model visibility**: manual chat prompts and
  scheduled/watch-ready reviews execute through one `chat.Service` and the same
  persistent OpenCode session, each run pins its model/session snapshot, and
  review runs stream live into the chat as marked review cards (with source,
  trigger, model, session and status). A unified **Stop analysis** control
  interrupts either an automatic review or a manual prompt; interruption is
  classified as `stopped` (not an error) and does not reset the session.
- **Isolated strategy backtests** for all 4 strategies with configurable
  capital, fees and synthetic market regimes; portfolio backtest across
  strategies with correlations.
- **Accounting & history**: immutable `run_id`s (no history mixing across
  restarts/reused ids), per-run/filtered/paginated trades, fixed equity
  aggregation (latest snapshot per run per minute), explicit realized
  gross/net/fees definitions and invariants, alert diagnostics with
  acknowledge/ignore, strategy templates, automation rules, portfolio analytics
  by period.
- **Grid protection** (legacy mechanisms restored): recenter on price move,
  drawdown shift (`maxLossPct` / `maxLoss`), cooldown (`minShiftInterval`),
  `maxShifts` pause, resume on `priceChangeThreshold` or `pauseDuration`, and
  manual **Recenter now**.
- **Multi-pair budgets**: independent base-asset accounting per coin
  (`ETH`, `BTC`, …), per-asset reconcile, configured `symbols`.
- **Safety**: global kill switch, risk limits (`maxBots`, budgets, pair
  exposure, global drawdown breaker measured on continuous managed equity so
  stopping/resizing bots does not create false drawdown, rebased peak on explicit
  Resume, live-mode halt handshake, mode/token/LAN header badges, confirmation
  prompts, audited agent actions.
- **Web UI**: beginner-friendly English Overview (status banner, big metrics,
  bot cards, live chart, results, activity, wizard), bot detail with
  Protection card and trade log, collapsed Pro tools, live health panel.
- **Chart**: bar window selector (`50/100/200/All`), padded Y auto-fit,
  wheel zoom, drag pan, double-click reset, trade markers/order levels with
  visibility toggles.
- **Embedded chat**: OpenCode agent in `.gullveig-chat/`, inline tool
  segments, markdown/code copy/export, quick prompts, token-free live context,
  new-chat reset, persistent session across restarts.
- **MCP**: stdio bridge (`gullveig-mcp`) and remote `/mcp` StreamableHTTP with
  full tool tracing and decision linkage.
- **Persistence**: SQLite history (bots, trades, equity, audit, decisions,
  agent actions, settings), archived stopped bots, backup script.
- **Observability**: `/status`, `/metrics` (Prometheus), reconcile/alerts,
  audit/trades/decisions/agent timeline/logs, CSV exports, webhook/Telegram
  alerts.
- **Testing**: Go unit/integration/race tests, offline smoke script,
  Playwright end-to-end suite.

## Architecture

One deterministic engine drives every interface:

```
cmd/
  app/           thin legacy single-bot CLI over the engine
  gullveigd/     all-in-one daemon: engine + HTTP API + web UI + embedded chat + MCP
  gullveig-mcp/  stdio MCP bridge (agent tools -> daemon HTTP)
  webdemo/       mock-backed server used by Playwright e2e and smoke
  agentsim/      scripted MCP agent simulator
  backtest/ check/ forecast/ forecastfw/ news/ pairs/ pairswf/ research/
internal/
  core/          Bot runtime (lifecycle, tick loop, fill/cancel routing)
  strategy/      strategies, protection controller, descriptions, orders view
  wallet/        isolated per-bot ledger (free/locked, cost basis, realized/unrealized)
  manager/       multi-bot manager: per-asset budgets, guardrails, fill-sync, alerts
  exec/          exchange/dry-run brokers, market funcs, strategy registry/catalog
  exchange/      Binance REST client, filters, mock client (spot/futures)
  market/        market analytics (volatility, ATR, trend, range, spread, suggest grid)
  forecast/      causal volatility/regime/direction forecast + research studies
  news/          RSS sentiment store and event study
  pairs/ futures/ cross-pair stat-arb and USDT-M futures research/execution
  backtest/      static grid model + full protected strategy simulator
  events/        in-process pub/sub + bounded event ring
  store/         SQLite repositories (bots, trades, equity, audit, decisions, agent actions)
  persist/       manager.Persistence adapter over store
  observability/ Tracker (reconcile/alerts/notifier), forward-run registry, log tail
  chat/ opencode/ embedded chat service + OpenCode process/session adapter
  mcpbridge/ mcpserver/ MCP client/server tools and call tracing
  watch/         persisted watch plans, deterministic watcher, periodic agent review scheduler
  api/           HTTP control plane (root + /api), auth/cookie/CSRF, CSV export
  web/           templates, CSS/JS assets, HTMX views, WS hub, history/obs pages
  config/ logger/ kline/ utils/
```

Data flow: `manager.Manager` allocates virtual quote and per-asset base budgets;
each `core.Bot` drives a `strategy.Strategy` that places orders via a broker and
settles fills against its `wallet.Ledger`. `Manager.RunSync` polls fills/cancels,
drains protection events (audit/bus/alerts), records trades/equity and enforces
the global drawdown breaker. The API and web UI read the same manager; the agent
and UI chat mutate state only through API/MCP tools.

## Requirements

- Go **1.26+**
- Node.js + Playwright only for the e2e suite (`cd e2e && npm install`)
- Optional: `opencode` CLI in `PATH` for the embedded assistant

## Quick Start

Run the all-in-one daemon from the directory containing `config.yaml`:

```bash
cp config.example.yaml config.yaml   # add testnet (or live) API keys
go build -o gullveigd ./cmd/gullveigd
./gullveigd
```

It starts the engine, HTTP API/web UI, embedded OpenCode chat and `/mcp`
StreamableHTTP, and prints the UI/API/MCP/chat addresses. It does **not**
auto-open a browser.

Default UI/API: <http://localhost:18090/> (listens on `:18090`, i.e. all
interfaces). For loopback-only use:

```bash
./gullveigd -addr 127.0.0.1:18090
```

For LAN access, set a token and open the UI once with it:

```bash
./gullveigd -token <secret>
# open once: http://<host>:18090/?token=<secret>  (exchanged for an HttpOnly cookie)
```

Common Make targets:

```bash
make gullveigd  # build ./gullveigd
make daemon     # build + run daemon
make test       # go test ./...
make race       # go test ./... -count=1 -race
make vet        # go vet ./...
make fmt        # gofmt -l .
make e2e        # Playwright tests (cd e2e)
make smoke      # offline webdemo smoke: auth/health/symbols/budget/overview/CSV
make screenshots # regenerate README screenshots via e2e/capture-screenshots.cjs
make backup     # timestamped copy of gullveig.db + chat session into backups/
make clean      # remove built binaries/state
```

## Configuration

See `config.example.yaml` for the full example. Key settings:

```yaml
mode: "testnet"                 # "testnet" or "live" (live also needs -allow-live)
logFile: "bot.log"
logFormat: "text"               # "text" or "json"

# Pairs available to wizard, markets, forecast, orphan cleanup and base budgets.
# Defaults to [trading.pair] when omitted.
symbols: ["ETHUSDT", "BTCUSDT", "SOLUSDT", "BNBUSDT", "XRPUSDT"]

api:
  live:   { key: "...", secret: "...", endpoint: "https://api.binance.com" }
  testnet:{ key: "...", secret: "...", endpoint: "https://testnet.binance.vision" }

state:
  ordersFile: "orders_state.json"
  pnlFile: "pnl_state.json"
  dbFile: "gullveig.db"

risk:                           # global guardrails
  maxBots: 10
  maxPerBotBudget: 500
  maxTotalBudgetPct: 0.9
  maxPairExposure: 500
  globalMaxDrawdownPct: 15      # safe defaults apply when omitted; explicit 0 disables
  largeFeeUsd: 0                # optional per-fill large-fee alert threshold (0 = off)

trading:
  pair: "ETHUSDT"               # default/primary pair (quote asset, legacy CLI)
  priceRange: 600               # total grid width in quote currency
  gridSize: 30                  # number of grid steps
  tradeAmount: 0.02             # base quantity per order
  maxLoss: 300                  # fallback absolute drawdown limit (when maxLossPct=0)
  maxLossPct: 10                # shift when drawdown > 10% of bot starting value (0 = use maxLoss)
  maxShifts: 10                 # max grid shifts before pausing (0 = unlimited)
  pauseDuration: "15m"          # max pause before retry without a price move
  priceChangeThreshold: 0.003   # relative move from pause price that resumes (0.003 = 0.3%)
  shiftThresholdMultiplier: 3.0 # recenter when |price-center| > multiplier * priceRange
  tickInterval: "15s"           # bot tick polling cadence
  minShiftInterval: "60s"       # cooldown between loss-driven shifts
  feeRate: 0.001                # per-side fee fraction (0.1%)
```

`config.yaml` is ignored by git; never commit real keys.

## Daemon Flags & Security

| Flag | Default | Purpose |
|---|---|---|
| `-addr` | `:18090` | HTTP listen address (binds all interfaces by default) |
| `-token` | empty | Require bearer token for API and cookie login for UI/WS |
| `-dry-run` | `false` | Simulate orders (no exchange order placement) |
| `-allow-live` | `false` | Explicit opt-in required for `mode: live` |
| `-alert-webhook` | empty | Optional outbound alert webhook URL |
| `-alert-telegram-token`, `-alert-telegram-chat` | empty | Optional Telegram alerts |
| `-opencode-bin` | PATH | Override `opencode` binary location |
| `-chat-dir` | `.gullveig-chat` | Embedded chat workspace directory |
| `-chat-disabled` | `false` | Disable embedded chat |

Security behavior:

- The UI header shows badges for **mode** (`TESTNET` / `PAPER` / `LIVE`),
  **auth** (`TOKEN AUTH` / `NO TOKEN`) and **network exposure** (`LAN` /
  `LAN OPEN`). The daemon logs a warning when `-token` is empty.
- With `-token`, a GET with `?token=` is exchanged for an
  `HttpOnly; SameSite=Strict` cookie and redirected (token is removed from the
  URL/history). API clients use `Authorization: Bearer <token>`.
- Mutating cross-origin requests and WebSocket upgrades are rejected.
- In `mode: live` the daemon boots **halted**; call `POST /resume` (or use the
  UI Resume control) to confirm live trading.
- Dangerous UI actions (stop bot, stop all, recenter, save risk limits) ask
  for confirmation.

## Multi-Pair Budgets & Reconciliation

`manager.NewWithBaseAssets(quote, map[asset]amount, ...)` tracks independent
free/reserved base budgets per asset. Each bot derives its base asset from its
symbol (`ETHUSDT -> ETH`, `BTCUSDT -> BTC`), reserves base only from that
asset, and returns remaining funds to the same asset when stopped. The legacy
`New(quote, base, ...)` constructor remains as a single-base compatibility
wrapper.

- Starting `BTCUSDT` with insufficient BTC fails with
  `insufficient base budget BTC: ...`; ETH funds are never borrowed.
- `/api/budget` returns `baseBalances` (`asset`, `total`, `reserved`,
  `available`) and `reservedBases`; the start wizard shows the available coin
  balance for the selected pair.
- Reconcile checks quote plus every configured base asset:
  `GET /api/reconcile` returns `assets[]` with expected/actual/drift/ok; status
  UI shows per-asset rows and alert messages list only drifted assets.
- Orphan cleanup on daemon startup covers every pair in `symbols` / `pair`.

## Strategies

`GET /strategies` (and MCP `list_strategies`) returns parameter metadata.

| Strategy | Description | Main parameters |
|---|---|---|
| `grid` | Symmetric buy/sell ladder around start price. | `priceRange`, `gridSize`, `tradeAmount` + grid protection params |
| `grid_guarded` | Grid with causal tick-history trend/volatility guard; pauses in strong moves and recenters on normalization. | grid params + `lookback`, `maxTrendPct`, `maxVolPct` |
| `dca` | Buys fixed quote chunks on drops and sells the position at a target above average entry. | `buyQuote`, `dropStepPct`, `takeProfitPct`, `buyOnInit` |
| `momentum` | Long/flat SMA crossover trend follower. | `fastTicks`, `slowTicks`, `tradeQuote`, `thresholdPct` |

Grid protection parameters (accepted by `grid` and `grid_guarded`, defaults
come from `config.yaml`; override per bot via wizard/API/MCP, `0` disables a
rule):

| Param | Meaning |
|---|---|
| `maxLossPct` | Shift when drawdown from peak profit exceeds this % of the bot's starting value (default `10`). |
| `maxLoss` | Fallback absolute USDT limit used when `maxLossPct = 0`. |
| `maxShifts` | Maximum shifts before pausing (`0` = unlimited). |
| `minShiftInterval` | Cooldown (seconds or duration string) between loss-driven shifts. |
| `pauseDuration` | If paused, retry after this duration (seconds or `"15m"`) even without a move. |
| `priceChangeThreshold` | Resume a paused grid after price moves this fraction from pause price (`0.003` = 0.3%). |
| `shiftThresholdMultiplier` | Recenter when `|price - center| > multiplier * priceRange`; `0` disables. |

Protection behavior and visibility:

1. Drawdown above the effective limit -> shift (cancels orders, re-centers at
   current price, resets peak profit) if cooldown elapsed and shifts remain.
2. Price leaves the range threshold -> immediate recenter (also counts as a
   shift).
3. Shift budget exhausted -> pause (all orders cancelled, funds unlocked);
   resuming resets the shift count and places a fresh grid.
4. Events `grid.shifted`, `grid.paused`, `grid.resumed`, `grid.recentered`,
   `guard.paused`, `guard.resumed` are audited, published on the event bus,
   mapped to alerts/notifications (`grid.paused` critical) and shown in Recent
   activity.
5. Bot detail `/ui/bots/{id}` shows a structured **Protection** card (state,
   guard pause, pause reason/price, shifts used, drawdown/limit, next trigger)
   and **Recenter now** (`POST /api/bots/{id}/recenter` or MCP
   `recenter_bot`), which clears pause/guard, resets shifts and places a fresh
   grid at the current market price.

## Web UI

Primary navigation: **Overview**, **Market**, **Results**; all expert pages
live under **Pro tools ▾**; system health is collapsed under **System health**.

- **Overview (`/`)**: on desktop a two-column dashboard — the large left
  column (~4/5) holds status/metrics/bot cards, the live **Market chart**, and
  Recent activity; the compact right sidebar holds **Waiting for opportunity**
  (watch plans with watcher progress, budgets/approval/expiry,
  `Start now`/`Cancel`, next assistant review, `Review now`, `Stop analysis`)
  and **Your results** (portfolio value in USDT, total profit since the saved
  starting value, 24h/7d/30d/since-start change, sparkline, peak/drawdown,
  breakdown and Set starting value/Use current as start controls). Below 1100px
  it collapses to one column with the
  sidebar between the chart and activity. Includes plain-language bot cards
  (`Now: ...` generated by the strategy, PnL/return, open orders/trades,
  Details, Stop), Start wizard, and detailed results behind **Show details**.
- **Start wizard**: four presets (Grid, Guarded grid, DCA + take-profit,
  Trend following), configured pair selector, quote/base budgets with
  available coin hint, collapsed Advanced settings including protection
  defaults.
- **Market chart**: pair chips + add pair, timeframes `1m/5m/15m/1h`, bars
  `50/100/200/All`, padded **Auto-fit** Y range, wheel zoom, drag pan,
  double-click reset, Orders/Trades overlay toggles, buy/sell markers and
  dashed open-order levels.
- **Bot detail (`/ui/bots/{id}`)**: live PnL stats, Protection card with
  Recenter now, open orders/state, equity chart, trade log with running
  position/PnL, audit trail; stopped bots remain archived and viewable.
- **Chat panel** on every page: see next section.
- **Pro tools** (existing URLs preserved):
  - `/markets` — last price, volatility, ATR, trend/range/spread/volume.
  - `/obs/history` — account-level **Portfolio value (USDT)** chart with
    period selector and starting-value baseline, plus legacy aggregated bot
    equity history + CSV export.
  - `/obs/trades` — enriched trade log (position, avg entry, trade/cum PnL,
    win rate, bot filter) + CSV export.
  - `/obs/audit`, `/obs/decisions`, `/obs/agent` (decision/tool/audit/trade
    timeline with `?decision=<id>` filter and `?format=json`), `/obs/alerts`,
    `/obs/forecast` (forecast/news + pushed forward runs), `/obs/logs`.
  - `/backtest` — protected grid backtest over recent klines.
  - `/settings` — global risk limits.
- **System health**: daemon status, kill switch (with explicit reason/equity
  vs peak details), mode, budgets per asset, drawdown usage over managed
  global equity (unallocated cash/base + active bots) vs peak, reconcile drift
  per asset, recent decisions/alerts.

## Embedded Chat (OpenCode + MCP)

`./gullveigd` starts an embedded OpenCode server in `.gullveig-chat/` with a
generated `.opencode/opencode.jsonc` (agent `gullveig-trader`, remote MCP at
`http://127.0.0.1:18090/mcp`, workspace/MCP permissions only) and persists the
active session in `.gullveig-session.json` so history is restored after
restart. If `opencode` is not installed, the UI still works and the chat panel
explains why it is unavailable.

Chat features:

- Opens on the newest message (bootstrap, reopen, reload); auto-follows near
  the bottom and shows `↓ Latest` when scrolled up.
- Modern bubbles/avatars/timestamps, safe Markdown (vendored `marked` +
  `DOMPurify`), code blocks with Copy, per-message copy, conversation export
  to Markdown.
- Inline tool segments in event order: compact tool names without
  `gullveig_` prefix, status icons (`✓/✗/…`), 3+ consecutive calls collapsed
  in `<details>` (errors auto-open), ordered `Message.Parts`.
- Token-free context summary (`N bots running · M paused · Total PnL ...`),
  quick prompts (`Status now`, `Why paused?`, `Show results`,
  `Pause risky bots`), `↺` New chat (starts a fresh session), model selector
  plus current-model badge, per-reply model badge, `Stop analysis`, and
  permission cards (`Allow once` / `Allow always` / `Reject`).
- **Automatic reviews in chat**: scheduled/watch-ready analyses stream live
  into the same session (global SSE `/chat/events`), appear as review cards
  with trigger/session/model/status, and still show model metadata after a
  reload without exposing the raw autonomous prompt as a `You` message.
  `Stop analysis` stops whichever run is active (automatic review or manual
  prompt); stopped runs are marked `stopped` and wait for the next regular
  review. Run metadata (source, session, model, status) is persisted in the
  `chat_runs` SQLite setting.

Chat API (under `/api/`): `GET /chat/status`, `GET /chat/bootstrap`,
`POST /chat/messages` (SSE `run_started/delta/tool/permission/stopped/run_finished/done/error`),
`GET /chat/events` (SSE live runs for all sources), `GET /chat/runs`,
`POST /chat/stop`, `POST /chat/reset`, `POST /chat/model`,
`POST /chat/permissions/{requestID}`.

## API Reference

The API is served both at the root and under `/api/`.

**Core / trading**

| Method & path | Purpose |
|---|---|
| `GET /health` | Liveness |
| `GET /budget` | Quote + per-asset base budgets, `baseBalances`, `reservedBases`, `halted` |
| `GET /bots`, `POST /bots` | List / start a bot (`symbol`, `strategy`, `params`, budgets, interval, optional `startPrice`) |
| `GET /bots/{id}`, `PATCH /bots/{id}`, `DELETE /bots/{id}` | Get / update params (stop+restart) / stop+archive |
| `POST /bots/{id}/recenter` | Cancel orders, clear protection pause, reset shifts, re-center at market price |
| `POST /bots/{id}/flatten`, `POST /close-positions`, `POST /emergency-flatten` | Market-sell positions and stop/halt bots |
| `POST /base/allocate` | Market-buy base asset from quote budget (or use `autoBuyBase` in start) |
| `GET /balances` | All account assets (free/locked/total, quote/base/untracked, reserved/available) |
| `GET /bots/{id}/ticks?limit=` | Recent tick debug telemetry |
| `GET /trades?run_id=&bot=&symbol=&side=&from=&to=&limit=&offset=` | Filtered/paginated trade history |
| `GET /equity/totals?from=&to=&points=` | Equity totals in range, downsampled to N points |
| `GET /bots/{id}/equity?from=&to=&limit=` | Filtered bot equity series |
| `PATCH /bots/{id}` | Update params (hot in-place when supported; `"hot": false` forces restart) |
| `POST /emergency-stop`, `POST /resume` | Kill switch (halt + stop all) / resume |
| `GET /portfolio`, `GET /pnl`, `GET /bots/{id}/equity` | Active-bot PnL and per-bot equity history |
| `GET /portfolio/stats?period=24h\|7d\|30d\|all`, `GET /portfolio/equity` | Account-level USDT portfolio stats (baseline, PnL/return, drawdown, history points, trading summary) and chart series |
| `GET /portfolio/baseline`, `PUT /portfolio/baseline` | Read/set manual starting value or `rebase=true` to use current value (audited) |
| `GET /symbols`, `GET /strategies` | Configured pairs, strategy catalog |
| `GET /chart-data?symbol&interval&limit` | Candles + symbol trades + open-order levels for the chart |
| `POST /backtest` | Protected grid backtest over klines |

**Risk / observability / exports**

| Method & path | Purpose |
|---|---|
| `GET /settings/risk`, `PUT /settings/risk` | Global guardrails |
| `GET /reconcile` | Quote + per-base expected/actual/drift (`assets[]`) |
| `GET /status` | Risk, reconcile, alerts, forward runs summary |
| `GET /metrics` | Prometheus text metrics |
| `GET /audit`, `GET /trades`, `GET /decisions`, `GET /equity/totals` | Operational history |
| `GET /export/trades.csv`, `/export/audit.csv`, `/export/decisions.csv`, `/export/equity.csv` | CSV downloads |
| `GET /alerts`, `POST /alerts/{id}/ack`, `POST /alerts/{id}/ignore` | Alert diagnostics/lifecycle |
| `GET /analytics/portfolio?period=day\|week\|month\|all` | Portfolio analytics by period (realized/net/fees/winrate/holding time) |
| `GET/PUT /templates`, `POST /templates/{name}/apply`, `DELETE /templates/{name}` | Strategy templates CRUD/apply |
| `GET/PUT /automation/rules`, `POST /automation/evaluate`, `GET /automation/results` | Declarative regime/risk automation rules |
| `GET/POST /watch-plans`, `GET/PATCH/DELETE /watch-plans/{id}`, `POST /watch-plans/{id}/start` | Persisted watch plans: list (dismissed hidden unless `?includeDismissed=1`)/create/get/update/dismiss/start (explicit only) |
| `GET /watch/log?limit=&planId=&event=` | Structured watcher/scheduler log (state transitions, snapshots, skip reasons, review runs) |
| `GET /agent/review`, `PUT /agent/review/settings`, `POST /agent/review/run`, `POST /agent/review/stop` | Periodic review scheduler status/settings/manual review (`?wait=1` runs synchronously) / stop active review or manual analysis |
| `POST /backtest/portfolio` | Multi-strategy portfolio backtest |
| `GET /forward`, `POST /forward/{name}`, `GET /forward/{name}` | External forward-run summaries |
| `GET /market/stats`, `/market/forecast`, `/klines`, `/news/sentiment` | Analytics |

**Agent / chat**

| Method & path | Purpose |
|---|---|
| `POST /agent/decision` | `report_decision` -> decision id |
| `POST /agent/actions`, `GET /agent/actions` | Traced MCP tool calls |
| `/api/chat/*` | Embedded chat endpoints (see above) |

## MCP Tools

`gullveig-mcp` bridges stdio MCP clients to the daemon; `/mcp` on the daemon
provides StreamableHTTP using the same tools.

```bash
make mcp
./gullveig-mcp -daemon http://localhost:18090
```

Flags: `-agent` (trace identity), `-session` (default generated), `-token`
(daemon bearer token).

Tools: `start_bot`, `stop_bot`, `recenter_bot`, `flatten_bot`,
`close_positions`, `emergency_flatten`, `resume_trading`, `clear_halt`,
`allocate_base`, `update_bot_params`, `list_bots`, `get_bot_status`,
`get_bot_ticks`, `get_budget`, `get_balances`, `emergency_stop`,
`report_decision`, `list_symbols`, `list_strategies`, `get_market_stats`,
`get_market_forecast`, `get_news_sentiment`, `get_klines`, `backtest_grid`,
`backtest_strategy`, `get_portfolio`, `get_status`, `get_reconcile`,
`get_alerts`, `get_audit`, `get_trades`, `get_equity`, `get_decisions`,
`get_agent_actions`, `get_risk_limits`, `set_risk_limits`, `suggest_grid`,
`get_automation_rules`, `set_automation_rules`, `evaluate_automation`,
`get_automation_results`, `list_strategy_templates`, `set_strategy_templates`,
`apply_template`, `delete_template`, `get_portfolio_analytics`,
`list_watch_plans`, `create_watch_plan`, `update_watch_plan`,
`cancel_watch_plan`, `start_watch_plan`, `get_agent_review_status`,
`set_agent_review_settings`, `run_agent_review`, `stop_agent_analysis`,
`get_portfolio_stats`, `set_portfolio_baseline`.

`create_watch_plan` accepts `symbol`, `strategy`, optional `params_json` and
individual strategy params, `budgetQuote`, `budgetBase`, `autoBuyBase`,
`approvalMode` (`agent_review` default or `notify`; legacy `auto` is
normalized to `agent_review` and never auto-starts), `reason`,
`expiresInHours` (default 24), and condition fields (`regime`
comma-separated, `minAtr`/`maxAtr`, `minAbsTrendPct`/`maxAbsTrendPct`,
`minVolatility`/`maxVolatility`, `minVolPercentile`/`maxVolPercentile` as
0..1, `minRangePct`/`maxRangePct`, `confirmChecks` default 3) or
`conditions_json`. `update_watch_plan` patches a watching/ready plan; provided
params/conditions replace the saved sets. `start_watch_plan` launches the bot
from the plan at the latest snapshot or current price. Review tools inspect
scheduler status, change the interval/cap, or request a manual review.

`start_bot` accepts `symbol`, `strategy`, `budgetQuote`, `budgetBase`,
`startPrice`, `intervalSeconds`, `autoBuyBase` and **all** strategy params:
grid (`priceRange`, `gridSize`, `tradeAmount` + protection `maxLoss`,
`maxLossPct`, `maxShifts`, `pauseDuration`, `priceChangeThreshold`,
`shiftThresholdMultiplier`, `minShiftInterval`), guarded grid (`lookback`,
`maxTrendPct`, `maxVolPct`), momentum (`fastTicks`, `slowTicks`, `tradeQuote`,
`thresholdPct`), DCA (`buyQuote`, `dropStepPct`, `takeProfitPct`, `buyOnInit`).
Generic per-bot risk params: `riskStopLossPct`, `riskTakeProfitPct`,
`maxLosingRoundtrips`, `maxExposureQuote`.
`update_bot_params` accepts the same protection fields; `recenter_bot` takes
`id` (and optional `decision_id`) and restarts the grid at the current price.

Agent tracing: call `report_decision` before mutations; mutating tools accept
optional `decision_id` (otherwise a recent decision in the session is linked;
unlinked mutating actions raise `agent_action_without_decision`). Every tool
call is traced (redacted args, result/error, duration) and visible on
`/obs/agent` and `/agent/actions`.

Example OpenCode MCP registration:

```json
{
  "mcp": {
    "gullveig": {
      "type": "local",
      "command": ["./gullveig-mcp", "-daemon", "http://localhost:18090"],
      "enabled": true
    }
  }
}
```

See `AGENT_PLAYBOOK.md` for the safe autonomous agent operating loop.

## Backtesting & Research

Backtesting is isolated from the live manager/account budgets:

1. **Full strategy simulation** (`backtest.RunStrategy`, used by
   `/ui/backtest`, `POST /backtest` and MCP `backtest_strategy`): replays the
   real `grid`, `grid_guarded`, `dca` or `momentum` strategy over OHLC candles
   (or a deterministic synthetic regime `range/low_vol/high_vol/trend_up/
   trend_down`) with a fresh ledger (`budgetQuote`/`budgetBase`), fees and fee
   overdraft buffer, so tight budgets no longer fail with
   `insufficient free quote for fee`. Returns bars, fills, winning/losing
   sells, gross/net realized, unrealized, fees, max drawdown, position,
   protection shifts/pauses/resumes and equity curve.
2. **Portfolio simulation** (`POST /backtest/portfolio`): runs multiple
   strategy allocations with independent budgets over shared time axis and
   returns combined equity, profit/return, drawdown and pairwise return
   correlations.
3. **Static CLI model** (`cmd/backtest`): simplified grid over a price series:

```bash
make backtest
./gullveig-backtest -range 600 -size 30 -amount 0.02 -fee 0.001 prices.csv
```

Research tools: `cmd/forecast`, `cmd/forecastfw`, `cmd/news`,
`cmd/research`, `cmd/pairs`, `cmd/pairswf`. All studies are causal (no
lookahead). Current validated findings:

- Grid with taker fees (~0.1%) has negative alpha in most regimes; trade step
  must exceed fee drag, and maker-fee/paper assumptions matter.
- Forecast volatility/regime works as a **defensive** filter (reduces drawdown
  and exposure) but not as a directional edge; live integration of the
  forecast filter into `grid_guarded` is intentionally not enabled by default.
- News sentiment and directional forecasts have not shown a stable
  short-horizon edge and are not used for trading.
- Pair/stat-arb (futures) is viable only at low maker fees (~0.02%/leg) and
  requires walk-forward validation; futures testnet may be geo-blocked.

## Operations, Risk & Automation

- **Halt reason**: `Manager` records `HaltInfo` (reason, message, actor, time,
  values); `/status`/`get_status` expose it and `start_bot` errors include the
  reason. `POST /resume` or MCP `resume_trading`/`clear_halt` clears the halt
  with audit. Default risk limits are safe when omitted (`maxBots=10`,
  `maxPerBotBudget=500`, `maxTotalBudgetPct=0.9`, `maxPairExposure=500`,
  `globalMaxDrawdownPct=15`); explicit `0` disables a limit. Limit changes are
  audited old→new.
- **Whitelist**: `symbols` in config is enforced by `Manager.Start` for API,
  web wizard and MCP; `GET /symbols` and `list_symbols` share the same list.
- **Flatten/close**: `flatten_bot` cancels orders, market-sells the bot's base
  position, settles fees/PnL and archives it; `close_positions` does this for
  all bots; `emergency_flatten` also engages the halt switch.
- **Per-bot risk policy**: generic stop-loss/take-profit/max exposure/max
  losing roundtrips triggers flatten + audit/alert for any strategy.
- **Hot updates**: `PATCH /bots/{id}` / `update_bot_params` apply params in
  place for grid/guarded/DCA/momentum preserving ledger and tick history; falls
  back to restart only when a strategy cannot hot-update (or `hot:false`).
- **Telemetry**: `GET /bots/{id}` / `get_bot_status` include `runId`,
  `telemetry` (position, avg entry, realized gross/net, unrealized, fees,
  strategy-specific SMAs/guard/DCA/grid values, open order details,
  timestamps/errors); `GET /bots/{id}/ticks` / `get_bot_ticks` return the last
  200 tick debug records.
- **Automation rules** (`GET/PUT /automation/rules`, engine tick 30s): declarative
  conditions on regime/ATR/trend/volatility with actions `stop_bots`/
  `pause_bots`, `recenter_grid`, `halt`, `switch_strategy`, cooldown and
  `dryRun`; every firing is audited/emitted and visible via
  `GET /automation/results`.
- **Strategy templates**: named presets stored in SQLite settings; apply to a
  symbol with optional budget overrides.
- **Alert diagnostics**: alerts carry id, first/last seen, count, details;
  acknowledge/ignore via API/UI; reconcile alerts list drifted/untracked assets.
- **Waiting for opportunity** (`internal/watch`, persisted in SQLite settings
  `watch_plans` / `agent_review` / `watch_log`): plans record
  strategy/params/budgets, conditions (regime, ATR, trend, volatility,
  volatility percentile, range, confirmation checks), approval mode and expiry.
  The deterministic watcher runs every 30s, requires `confirmChecks`
  consecutive matches (default 3), resets on failure, expires plans, marks
  started plans `ended` when their bot disappears, emits audit/events/alerts,
  and logs condition changes/snapshots/reasons to `watch_log`. It is
  observation/safety-only and never starts bots; only an explicit
  `start_watch_plan`/API start after review launches a bot. Dismissing a plan
  hides its tile without stopping a live bot; active duplicates per
  symbol+strategy are rejected. The
  review scheduler is deliberately rare — default **15 minutes**, minimum 5
  minutes, max 96/day — with single-flight execution, 5-minute retry cooldown
  when chat is busy/unavailable, and event-triggered reviews for ready plans
  separated by a 60s minimum gap. Review prompts include plan/runtime context
  and require a final `report_decision` (including `action="wait"`) plus
  concrete watch-plan creation/update; manual `Review now` bypasses the
  schedule and daily cap. Reviews run in the shared chat session, record their
  pinned model/session/run id in history and `chat_runs`, stream into the chat
  UI, and can be stopped with `Stop analysis` / `POST /agent/review/stop` /
  `stop_agent_analysis` (recorded as `stopped`, no immediate retry).
- **Analytics**: `GET /analytics/portfolio` groups realized gross/net, fees,
  winrate and FIFO average holding time by run/strategy/symbol for day/week/
  month/all or a custom `from`/`to`.

## Persistence, Restore & Backups

- SQLite `gullveig.db` stores bots (running + archived stopped), trades,
  per-bot equity snapshots, account-level portfolio history
  (`portfolio_equity`), decisions, agent actions, audit, settings and recent
  chat run metadata (`chat_runs`); the portfolio baseline is stored in the
  `portfolio_baseline` setting and never silently overwritten.
- Chat session id is stored in `.gullveig-chat/.gullveig-session.json` and
  restored if it belongs to the workspace.
- `./scripts/backup.sh` (or `make backup`) copies the DB and chat session into
  `backups/` with a UTC timestamp. Back up before upgrades or live use.

## Testing & Development

```bash
go test ./... -count=1 -race   # full Go suite with race detector
go vet ./...
gofmt -l .                     # must be empty
./scripts/smoke.sh             # offline webdemo smoke with token auth
cd e2e && npx playwright test  # 18 Playwright e2e tests
./scripts/screenshots.sh       # regenerate docs/screenshots/*.png
```

`cmd/webdemo` is a mock-exchange server (no network) configured with two
Playwright servers (`:18080` without token, `:18081` with `-token secret`).
It also supports `-screenshots` to seed deterministic rich demo state for
`e2e/capture-screenshots.cjs` (used by `scripts/screenshots.sh`).
E2E covers auth cookie flow, overview, wizard presets/pair hint, chat
scroll/quick prompts/reset, chart auto-fit/zoom/pan/overlay toggles, bot detail
protection + recenter, observability pages, settings/backtest safety, the
Waiting for opportunity panel (watch plan review now, cancel, start), and the
desktop two-column layout + live scheduled-review chat cards with pinned model
and Stop analysis for both automatic reviews and manual prompts, plus USDT
portfolio statistics, baseline controls and the portfolio history chart.

## Requirements

- Go **1.26+**

## License

MIT
