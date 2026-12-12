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

```
cmd/
  app/        main bot loop (grid placement, polling, risk decisions)
  check/      account / volatility inspection utility
  backtest/   CLI that runs the grid simulator over a prices file
internal/
  config/     YAML config + parsed durations/defaults
  exchange/   Binance client, Client interface, filters, mock client
  logger/     leveled logger (text/JSON, dual file+stderr)
  order/      order store (atomic JSON persistence) + manager (sync/counter orders)
  pnl/        portfolio math + PnL tracker (atomic JSON, bounded history)
  risk/       drawdown/shift/pause checker and state machine
  trader/     grid generation and order placement
  utils/      atomic file writes, pair parsing
```

Data flow each tick: fetch account + ticker → compute PnL/drawdown → ask the
risk manager for an action → place/adjust the grid. Fills are detected by
polling order status; each fill spawns a counter order on the opposite side.

## Quick Start

```bash
cp config.example.yaml config.yaml   # then add your API keys
make build      # build the bot
make run        # build and run
make check      # build account/volatility checker utility
make backtest   # build the backtest CLI
make test       # run all tests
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

state:
  ordersFile: "orders_state.json"
  pnlFile: "pnl_state.json"

trading:
  pair: "ETHUSDT"
  priceRange: 600        # total grid width (quote currency)
  gridSize: 30           # number of steps
  tradeAmount: 0.02      # base-asset quantity per order
  maxLoss: 300           # max drawdown before pausing (quote currency)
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
./gullveigd -addr :8080        # dashboard: http://localhost:8080/
```

Flags: `-addr` (listen address), `-token` (optional bearer token for API/UI/WS),
`-dry-run` (simulate orders, no exchange calls), `-allow-live` (required for
`mode: live`). The API is served both at the root and under `/api/`.

In `mode: live` the daemon boots **halted** (no trading, no auto-restore); an
operator must `POST /resume` (or use the Settings/Resume control) to confirm
trading. This is the live-confirmation handshake.

`gullveig-mcp` is a stdio MCP server that bridges an MCP client (e.g. the
OpenCode agent) to the daemon:

```bash
make mcp
./gullveig-mcp -daemon http://localhost:8080
```

Exposed MCP tools: `start_bot`, `stop_bot`, `list_bots`, `get_bot_status`,
`get_budget`, `emergency_stop`, `report_decision`, `list_symbols`,
`get_market_stats`, `get_klines`, `backtest_grid`.

Register it in your OpenCode MCP configuration (schema varies by version):

```json
{
  "mcp": {
    "gullveig": {
      "type": "local",
      "command": ["./gullveig-mcp", "-daemon", "http://localhost:8080"],
      "enabled": true
    }
  }
}
```

The agent should call `report_decision` before acting so its reasoning appears
in the dashboard's live feed.

## Requirements

- Go 1.24+

## License

MIT
