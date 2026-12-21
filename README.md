# projectGullveig

Automated grid trading bot for Binance, written in Go.

A grid bot places a ladder of buy and sell limit orders around a center price.
When the market oscillates, orders fill and are re-placed on the opposite side,
capturing the spread. This implementation adds risk management (drawdown-based
shifting and pausing), crash-safe state persistence, and a self-contained
backtester.

## Features

- Symmetric grid of buy/sell limit orders around a center price
- Automatically places a counter order when a limit order fills
- Shifts the grid when the market moves significantly (with a configurable cooldown)
- Pauses trading when drawdown exceeds a limit, resumes on favorable movement
- Honors exchange filters (tick size, step size, minimum notional) when placing orders
- Persists order and PnL state atomically for crash recovery
- Structured logging to file + stderr (text or JSON)
- Backtester to evaluate grid parameters on a historical price series
- Supports Binance live and testnet environments

## Architecture

One deterministic engine drives everything (CLI, daemon, agent):

```
cmd/
  app/        thin single-bot CLI over the engine
  gullveigd/  long-running daemon: engine + HTTP API + web UI + console
  gullveig-mcp/  MCP stdio bridge (agent tools -> daemon HTTP)
  webdemo/    mock-backed server for Playwright e2e
  check/ backtest/
internal/
  core/       Bot runtime (lifecycle, tick loop, fill/cancel routing)
  strategy/   Strategy interface + grid implementation (wallet-backed)
  wallet/     per-bot ledger (free/locked, cost basis, realized/unrealized)
  manager/    BotManager: lifecycle, virtual budgets, guardrails, fill-sync, brake
  exec/       exchange broker, market funcs, dry-run broker, strategy registry
  store/      SQLite: bots, trades, equity, audit, settings
  persist/    manager.Persistence adapter over store
  market/     analytics: volatility, ATR, trend, range, spread, klines
  backtest/   grid simulator
  events/     in-process pub/sub + ring buffer
  api/        HTTP control plane + bearer auth
  web/        dashboard, WebSocket hub, HTMX screens, embedded assets
  exchange/ config/ logger/ utils/
```

Data flow: `BotManager` allocates a virtual budget per bot; each `core.Bot`
drives a `strategy` which places orders via `exec.ExchangeBroker` and settles
fills against its `wallet.Ledger`. `manager.RunSync` polls fills/cancels,
records trades and equity snapshots, and enforces the global drawdown brake.

## Quick Start

```bash
cp config.example.yaml config.yaml   # then add your API keys
make build      # build the bot
make run        # build and run
make check      # build account/volatility checker utility
make backtest   # build the backtest CLI
make test       # run all tests
make race       # go test ./... -count=1 -race
make smoke      # offline end-to-end smoke (webdemo + auth + API/UI)
make backup     # timestamped copy of gullveig.db + chat session into backups/
make vet        # go vet
make fmt        # list files that need gofmt
make fresh      # clean state files (orders, pnl)
```

## Configuration

See `config.example.yaml` for the full set of options. Key fields:

```yaml
mode: "testnet"          # "live" or "testnet"
logFile: "bot.log"
logFormat: "text"        # "text" or "json"
symbols: ["ETHUSDT", "BTCUSDT"]  # available pairs; defaults to trading.pair

state:
  ordersFile: "orders_state.json"
  pnlFile: "pnl_state.json"

trading:
  pair: "ETHUSDT"
  priceRange: 600        # total grid width (quote currency)
  gridSize: 30           # number of steps
  tradeAmount: 0.02      # base-asset quantity per order
  maxLoss: 300           # fallback absolute drawdown limit (when maxLossPct=0)
  maxLossPct: 10         # shift when drawdown > 10% of bot starting value (0 = use maxLoss)
  maxShifts: 10          # max grid re-centers before pausing
  pauseDuration: "15m"
  priceChangeThreshold: 0.003
  shiftThresholdMultiplier: 3.0
  tickInterval: "15s"    # polling cadence
  minShiftInterval: "60s" # minimum time between re-centers
```

## Backtesting

The backtester runs the grid simulation over a price series (one price per
line, or CSV with price in the first column):

```bash
make backtest
./gullveig-backtest -range 600 -size 30 -amount 0.02 -fee 0.001 prices.csv
```

It reports round trips, win rate, realized PnL, average profit per round trip,
and max drawdown.

> The simulator is a simplified, long-biased grid model intended for relative
> parameter comparison, not an exact replay of live execution.

## Live control daemon & agent (MCP)

`gullveigd` runs the trading engine, the HTTP control API and a live web
dashboard (real-time events over WebSocket, uPlot chart, HTMX controls):

```bash
make gullveigd
./gullveigd                    # dashboard: http://localhost:18090/ (default -addr :18090)
```

Flags: `-addr` (listen address, default `:18090`), `-token` (optional bearer/cookie
token for API/UI/WS), `-dry-run` (simulate orders, no exchange calls),
`-allow-live` (required for `mode: live`), `-alert-webhook`,
`-alert-telegram-token`, `-alert-telegram-chat` (optional outbound alerts),
`-chat-dir` (default `.gullveig-chat`), `-chat-disabled`, `-opencode-bin`.
The API is served both at the root and under `/api/`.

**Multi-pair budgets & exposure:** `Manager` tracks per-asset base budgets
(`ETH`, `BTC`, …) independently: every bot reserves base from its own symbol's
asset, rejects "insufficient base budget BTC" instead of borrowing ETH,
absorbs profits/positions back into the same asset on stop, and reconcile
compares quote plus every configured base asset (`/api/reconcile` returns
`assets[]`, status shows per-asset expected/actual/drift). The start wizard
lists configured pairs, updates `Base budget (ETH/BTC/…)` dynamically and
shows the available coin balance from `/api/budget` (`baseBalances[]`).
A missing/unsafe setup is visible in the header badges: mode (`TESTNET`,
`PAPER`, `LIVE`), auth (`TOKEN AUTH`/`NO TOKEN`) and network exposure (`LAN` /
`LAN OPEN`). The daemon logs a warning when `-token` is empty; use
`-addr 127.0.0.1:18090` for loopback-only or `-token` for LAN access.

**One-command start:** `./gullveigd` from the directory containing `config.yaml`
starts the engine, HTTP API/web UI and the embedded OpenCode trading chat. It
prints the UI/API/MCP addresses (no browser auto-open). Embedded chat uses a
dedicated workspace `.gullveig-chat/` in the run directory with generated
`.opencode/opencode.jsonc` (agent `gullveig-trader`, remote MCP at
`http://127.0.0.1:18090/mcp`, permissions restricted to MCP tools + workspace)
and `.gullveig-session.json` (the session is restored on restart if it belongs
to this workspace). If `opencode` is missing, the UI still works and the chat
panel reports why it is unavailable.

Chat API (served under `/api/`): `GET /chat/status`, `GET /chat/bootstrap`,
`POST /chat/messages` (SSE events `delta/tool/permission/done/error`),
`POST /chat/stop`, `POST /chat/reset` (new session), `POST /chat/model`,
`POST /chat/permissions/{id}`.
The UI has a floating Chat panel on every page; manual bot controls remain.
Chat also shows a token-free live bot/PnL summary at the top, quick prompt
chips (`Status now`, `Why paused?`, `Show results`, `Pause risky bots`), a
`↺` New chat button, per-message copy, conversation export and clearer
permission cards (`Allow once` / `Allow always` / `Reject`).
Registered strategies: `grid`, `grid_guarded` (tick-history trend/volatility
guard), `dca` (spot DCA + take-profit), `momentum` (spot long/flat SMA trend).
`GET /strategies` / MCP `list_strategies` expose parameter schemas; the start
form has a strategy selector and matching fields.

Observability surface:
- `/` dashboard (status cards, halted banner, risk usage, reconcile drift,
  alerts, bot table auto-refresh, budget chart, reconnecting WS live feed);
- `/obs/forecast`, `/obs/history`, `/obs/trades`, `/obs/audit`,
  `/obs/decisions`, `/obs/agent`, `/obs/alerts`, `/obs/logs`;
- Beginner-friendly **Overview** home (`/`): plain status banner (Trading
  active / paused / no bots), three big metrics (Total PnL, In bots, Free to
  use), bot cards with a one-line "what is it doing now" description
  (`strategy.Describer`), friendly strategy titles, PnL/return per bot, and a
  live **Market chart** (`/chart-data`) for selected pairs with timeframes
  (1m/5m/15m/1h), buy/sell trade markers and open-order price levels.
- Start wizard with four plain-language presets (Grid, Guarded grid,
  DCA + take-profit, Trend following) and advanced parameters collapsed.
- Results section shows simple profit first and detailed numbers behind
  "Show details"; Recent activity shows human-readable trades/assistant
  decisions. Expert pages moved under the **Pro tools ▾** menu (existing URLs
  unchanged) and system health is collapsed under "System health".
- Bot detail `/ui/bots/{id}` shows PnL statistics, open orders/state, bot trade
  log and audit; stopped bots stay archived and viewable.
- Total PnL = net worth − initial worth = realized + unrealized − fees with
  Return %.
- `/obs/trades` is a human-readable trade log with running position, average
  entry, per-trade realized PnL, cumulative PnL and closed win rate;
- `/ui/bots/{id}` shows rich bot stats (PnL/return/fees/trade counts/win rate),
  open orders + strategy state, per-bot trade log, audit trail and an
  auto-refreshing equity chart; stopped bots are archived in SQLite and remain
  viewable at `/ui/bots/{id}`;
- Chat renders assistant Markdown safely (vendored marked + DOMPurify) with
  code blocks (copy button), lists, tables and links; modern bubbles/avatars/
  timestamps/composer; the panel opens on the newest message (also after
  reload/reopen), auto-follows near the bottom, and shows a **↓ Latest**
  button when you scroll up; tool calls are inline compact segments in the
  message at the point they occurred (short names without `gullveig_` prefix,
  icon status ✓/✗/…, duplicates deduped by call id; 3+ consecutive calls
  collapse into a `<details>` summary, auto-open on errors; ordered
  `Message.Parts` preserve history order);
- Market chart has a visible-bar selector (`50 / 100 / 200 / All`), a taller
  responsive canvas, padded **Auto-fit** Y scaling on the visible prices
  (open-order lines outside the visible range are not drawn instead of
  squashing the chart), mouse-wheel zoom, drag-to-pan, double-click reset and
  an `Auto-fit` button; Y re-fits automatically while zooming/panning;
- Grid protection is active for `grid` and `grid_guarded` via
  `strategy.GridProtection` (config `trading.maxLoss`, `maxShifts`,
  `pauseDuration`, `priceChangeThreshold`, `shiftThresholdMultiplier`,
  `minShiftInterval` are used as daemon defaults and shown in the wizard's
  Advanced settings; per-bot params can override or disable with 0):
  recenter when `|price-center| > shiftThresholdMultiplier * priceRange`;
  shift on drawdown above `maxLoss` with `minShiftInterval` cooldown; after
  `maxShifts` pause (cancel orders) and resume on a `priceChangeThreshold`
  move from the pause price or after `pauseDuration`, resetting the shift
  count and recentering. State/Describe expose pause reason/shifts; protection
  events (`grid.shifted`, `grid.paused`, `grid.resumed`, `grid.recentered`,
  `guard.paused`, `guard.resumed`) are audited, published on the event bus,
  raised as alerts/notifications and shown in the human Recent activity feed.
  `maxLossPct` protects a bot relative to its starting value (default 10%);
  `maxLoss` is the fallback absolute limit when `maxLossPct=0`. Bot detail has
  a structured **Protection** card (state, pause reason, shifts, drawdown,
  next trigger) and a **Recenter now** button (`POST /bots/{id}/recenter` /
  MCP `recenter_bot`) that cancels orders, clears pause/guard state, resets
  shifts and places a fresh grid at the current price;
- Backtest (`RunGrid` / `/ui/backtest` / `POST /backtest`) runs the real grid
  strategy including protection rules and reports protection shifts/pauses/
  resumes, net worth, fees and max drawdown %;
- Chart overlay toggles hide/show open-order levels and trade markers;
- CSV exports: `GET /export/trades.csv`, `/export/audit.csv`,
  `/export/decisions.csv`, `/export/equity.csv` (links on the obs pages);
- `/obs/agent` merges agent decisions, traced MCP tool calls, audit and trades
  into one timeline; `?decision=<id>` filters one decision trace and
  `?format=json` exports it; dashboard/status panel shows recent agent decisions;
- `GET /status` (risk/reconcile/alerts/forward JSON), `GET /metrics`
  (Prometheus text), `GET /audit`, `GET /trades`, `GET /equity/totals`,
  `GET /decisions`, `GET /forward`, `POST /forward/{name}` (runner summary).
- With `-token`, open `/?token=<token>` once: the token is exchanged for an
  HttpOnly SameSite=Strict cookie and removed from the URL; browser UI/WS then
  authenticate via cookie, API clients use `Authorization: Bearer <token>`.
- `forecastfw -daemon-url http://localhost:18090 -run-name 15m` can push its
  `summary.json` for live monitoring on `/obs/forecast` (stale runs alert).

In `mode: live` the daemon boots **halted** (no trading, no auto-restore); an
operator must `POST /resume` (or use the Settings/Resume control) to confirm
trading. This is the live-confirmation handshake.

`gullveig-mcp` is a stdio MCP server that bridges an MCP client (e.g. the
OpenCode agent) to the daemon:

```bash
make mcp
./gullveig-mcp -daemon http://localhost:18090
```

Exposed MCP tools: `start_bot`, `stop_bot`, `recenter_bot`, `list_bots`, `get_bot_status`,
`get_budget`, `emergency_stop`, `report_decision`, `list_symbols`,
`get_market_stats`, `get_market_forecast`, `get_news_sentiment`, `get_klines`,
`backtest_grid`, `update_bot_params`, `get_portfolio`, `get_status`,
`get_reconcile`, `get_audit`, `get_trades`, `get_equity`, `get_decisions`,
`get_agent_actions`, `list_strategies`, `get_risk_limits`, `set_risk_limits`,
`suggest_grid`.

`gullveig-mcp` flags: `-agent` (identity recorded in traces), `-session`
(default generated), `-token` (daemon bearer token). `report_decision` returns a
decision `id`; mutating tools accept optional `decision_id` to link the action
to the decision (if omitted, a recent decision from the same session is used;
unlinked mutating actions raise an `agent_action_without_decision` alert).
Every MCP tool call is traced (tool, redacted args, result, duration, error)
and visible on `/obs/agent` / `GET /agent/actions` / `get_agent_actions`.

Register it in your OpenCode MCP configuration (schema varies by version):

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

The agent should call `report_decision` before acting so its reasoning appears
in the dashboard's live feed.

## Pairs / stat-arb (futures)

Market-neutral spread strategy (requires shorting -> USDT-M futures). Dry-run
fetches real public klines and simulates orders:

```bash
make pairs
./gullveig-pairs -a ETHUSDT -b BTCUSDT -interval 1h -lookback 100 \
  -entryZ 2 -exitZ 0.3 -stopZ 4 -notional 500 -dry-run -steps 1
```

Live (futures testnet/live) requires futures API keys:

```bash
./gullveig-pairs -dry-run=false -key <key> -secret <secret> \
  -fapi https://testnet.binancefuture.com -a ETHUSDT -b BTCUSDT
```

Walk-forward parameter validation:

```bash
make pairswf && ./gullveig-pairswf -fee 0.0002
```

Research finding: pairs alpha is positive only at low (futures maker) fees;
at spot fees (0.05%/leg) it does not survive. On 1h ETH/BTC (~250d, causal),
lookback~100 gave +14..26% OOS net with Sharpe up to 1.6 at 0.02%/leg, but the
edge is modest and fee-sensitive; validate walk-forward and forward-test first.

## Requirements

- Go 1.24+

## License

MIT
