# ProjectGullveig — План: торговий агент + веб-панель

## Бачення
Перетворити наявного grid-бота на **платформу, якою керує OpenCode-агент**:
агент сам обирає пари та параметри, запускає/зупиняє боти, а детермінований
рушій виконує угоди. Додатково — **веб-панель** для ручного керування й
реального часу моніторингу агента та ботів.

Головний принцип: **агент вирішує ЩО і ЯК, рушій виконує УГОДИ.** LLM не в
гарячому шляху розміщення ордерів; агент працює як менеджер ботів.

## Зафіксовані рішення
| Аспект | Рішення |
|---|---|
| Інтеграція з OpenCode | `gullveigd` (довгоживучий демон) + `gullveig-mcp` (stdio→HTTP) |
| Автономія на старті | testnet-автономія; live — з підтвердженням |
| Капітал | віртуальні суб-бюджети на бота + reconciliation |
| Стратегії | grid зараз + інтерфейс `Strategy` для майбутніх |
| UI | HTMX + Go-шаблони (embed.FS) |
| Реальний час | WebSocket |
| Доступ | 127.0.0.1 за замовчуванням + bearer-токен; live → токен обов'язковий |
| Фід агента | MCP-tool `report_decision(summary, rationale, action)` |
| Back-compat | лишаємо `cmd/app` тонкою обгорткою |
| Графіки | вендоримо uPlot в `embed` |
| Pair universe | whitelist у конфізі + `list_symbols` для всіх |
| Залежності | `mark3labs/mcp-go`, `modernc.org/sqlite`, `gorilla/websocket` (підняти з indirect) |

## Ключовий рефактор — ізоляція капіталу
Зараз бот прив'язаний до всього акаунта (`netWorth` по всіх активах), один
процес = одна пара. Для мульти-бот це не працює.

- кожен `BotInstance` має **віртуальний бюджет** (виділені quote/base);
- трейди й PnL рахуються в межах бюджету бота;
- `BotManager` гарантує `Σ reserved ≤ реальний доступний баланс`;
- періодична **reconciliation** (report-only): порівняння Σledger з реальними
  балансами + відкритими ордерами, drift показується у статусі.

## Архітектура
```
        OpenCode agent (LLM)
               │  MCP tools
        ┌──────▼───────┐
        │ gullveig-mcp │  stdio → HTTP
        └──────┬───────┘
               │ HTTP /api/*
        ┌──────▼──────────────────────────────┐
        │ gullveigd (демон)                    │
        │  ├─ Control API (/api/*)             │
        │  ├─ Web UI (HTMX, embed) + /ws       │
        │  ├─ EventBus (pub/sub + ring)        │
        │  ├─ BotManager (multi-pair)          │
        │  ├─ Market analytics + Backtester    │
        │  ├─ Guardrails + audit + kill switch │
        │  └─ BotInstance × N (grid engine)    │
        └────────┬────────────────────────────┘
                 │ Binance REST (rate-limited)
             Exchange
```
Окремий демон тому, що торги мають тривати незалежно від сесії/перезапуску
агента; `gullveig-mcp` — лише міст.

## Структура пакетів
```
cmd/
  gullveigd/     # engine + HTTP API + WebSocket + вбудована панель
  gullveig-mcp/  # MCP stdio → HTTP
  gullveig/      # back-compat: один бот (тонка обгортка)
  check/ backtest/
internal/
  core/          # BotInstance: стратегія-агностичний рантайм
  strategy/      # Strategy interface + grid-реалізація
  wallet/        # per-bot ledger (бюджет, інвентар, realized/unrealized)
  manager/       # BotManager: lifecycle, резервація, reconciliation
  store/         # SQLite: bots, trades, equity, audit, settings
  api/           # HTTP control/read handlers
  web/           # templates, статика (embed), WebSocket hub
  events/        # pub/sub + ring buffer
  mcp/           # MCP tool-контракти + мапінг на API
  market/        # analytics: volatility/ATR/spread/klines
  backtest/      # + завантаження реальних klines
  exchange/ config/ logger/ risk/ utils/
```

## Інтерфейс стратегії
```go
type Strategy interface {
    Name() string
    Init(ctx context.Context, m market.Snapshot, p map[string]any, w *wallet.Ledger) error
    OnTick(ctx context.Context, m market.Snapshot) error   // ставить/скасовує ордери
    OnFill(ctx context.Context, f Fill) error
    State() any
}
```
Стратегія ходить у біржу лише через `Broker` (фільтри, rate-limit, облік у
`Ledger`) — чисті тести й ізоляція.

## Wallet / бюджети
`wallet.Ledger`: `QuoteFree`, `BaseFree`, realized PnL, cost basis;
`ApplyFill(buy/sell)`; `Snapshot()`.
`manager.BotManager`: на `start_bot` перевіряє `available = realBalance −
Σreserved`, резервує `budget`; на `stop` — звільняє й фіксує результат;
reconciliation — report-only.

## Персистентність — SQLite (`modernc.org/sqlite`, без CGO)
| Таблиця | Поля |
|---|---|
| `bots` | id, symbol, strategy, params_json, budget_quote, status, mode, created_at, stopped_at |
| `trades` | id, bot_id, symbol, side, price, qty, fee, order_id, ts |
| `equity` | bot_id, ts, net_worth, realized, unrealized, drawdown |
| `audit` | id, ts, actor, action, payload_json, result |
| `settings` | key, value (глобальні ліміти) |

## HTTP control API (демон)
| Метод | Endpoint | Призначення |
|---|---|---|
| GET | `/health` | живість |
| GET | `/api/symbols` | доступні пари + метрики |
| GET | `/api/market/stats?symbol&window` | vol/ATR/trend/spread |
| GET | `/api/klines?symbol&interval&limit` | свічки |
| POST | `/api/backtest` | прогін параметрів на реальних klines |
| POST | `/api/bots` | створити/запустити бота |
| GET | `/api/bots` `/api/bots/{id}` | список / статус |
| PATCH | `/api/bots/{id}` | змінити параметри |
| DELETE | `/api/bots/{id}` | зупинити |
| GET | `/api/portfolio` `/api/pnl` | агреговано |
| POST | `/api/emergency-stop` | kill switch |
| GET/PUT | `/api/settings/risk` | глобальні ліміти |
| GET | `/ws` | WebSocket стрім подій |
| GET | `/` + `/assets/*` | веб-панель (embed) |

## Веб-панель (HTMX + WebSocket + uPlot)
- **HTMX** — дії (форми/кнопки: start_bot, stop, backtest, emergency):
  сервер віддає HTML-фрагмент, `hx-swap` його вставляє.
- **WebSocket** — живі оновлення: сервер пушить JSON `{type, botId, ts, data}`,
  малий JS-модуль оновлює плитки/рядки/графіки (uPlot).
- Перший рендер — server-side шаблон; далі WS тримає сторінку актуальною.

Екрани:
- **Dashboard** — портфель, realized/unrealized PnL, drawdown, equity-графік, алерти
- **Bots** — список: пара, стратегія, параметри, бюджет, PnL, спарклайн; start/stop/edit
- **Bot detail** — угоди, equity, відкриті ордери, лог
- **Markets** — таблиця пар (vol/ATR/spread) → backtest → start
- **Agent activity** — стрім tool-calls агента + `report_decision` (обґрунтування)
- **Settings** — ліміти, emergency-stop, testnet/live
- **Backtest** — запуск параметрів, метрики + графік

Ручне керування = той самий API, що й MCP → однакові валідації й запобіжники;
обидва актори (людина/агент) пишуться в `audit`.

### EventBus + WebSocket
`internal/events`: pub/sub + кільцевий буфер. Типи подій: `equity.tick`,
`bot.started`, `bot.stopped`, `bot.pnl`, `trade`, `risk.alert`, `agent.action`,
`audit`. `internal/web/ws`: hub з клієнтами, broadcast, drop-slow-client, auth.
Формат повідомлення: `{type, botId, ts, data}`.

## MCP-інструменти
1:1 до API: `list_symbols`, `get_market_stats`, `get_klines`, `backtest_grid`,
`start_bot`, `stop_bot`, `list_bots`, `get_bot_status`, `update_bot_params`,
`get_portfolio`, `emergency_stop`, `set_risk_limits`, `report_decision`.

Підключення в OpenCode — секція `mcp` (local, `command: gullveig-mcp`). Окремо
— **skill/плейбук** (системний промпт: як обирати пари, валідувати через
backtest, коли зупиняти).

## Безпека (testnet-автономія)
- демон стартує в `testnet`; `live` — лише з `--allow-live` + підтвердження;
- глобальні ліміти: `max_bots`, `max_total_budget_pct`, `max_per_bot_budget`,
  `max_pair_exposure`, `global_max_drawdown_pct` → авто `emergency_stop`;
- `start_bot` валідує: символ, фільтри, `budget ≥ minNotional·grid`, параметри;
- **dry-run** режим (логи без реальних ордерів) для розробки агента;
- **audit log** кожної мутації (actor/payload/result);
- агент **не може** слати сирі ордери — лише керувати ботами.

## Аналітика для вибору пар
`get_market_stats(symbol, window)` → σ дохідностей (volatility), ATR, тренд
(нахил EMA/лінійна регресія), 24h volume, спред. Перевірка параметрів —
`backtest_grid` на тих самих klines.

## Дорожня карта (TDD)
| # | Deliverable | Definition of Done |
|---|---|---|
| A | `wallet.Ledger` + `core.Bot` (ізоляція капіталу) | ledger/bot тести; один бот = як зараз |
| B | `BotManager` + `gullveigd` HTTP + SQLite | 2+ боти одночасно; manager/httptest/sqlite зелені |
| B+ | `events` + WS hub + HTMX-панель (embed) | живі оновлення; ручне керування працює |
| C | `market` analytics + real-klines backtest | /market/stats, /klines, /backtest |
| D | `gullveig-mcp` + `report_decision` | агент бачить tools; дії у фіді |
| E | Guardrails + audit + kill switch + testnet-default | відмови за бюджет/ліміти/live |
| F | Agent skill/playbook + testnet autonomy loop | e2e: пара→backtest→start_bot |

Кожен етап: `go build`, `go vet`, `go test -race`, `gofmt` чисті; тести спершу.

## Тестування веб-шару
- `events` bus: доставка, ring buffer, відкидання повільного клієнта
- `ws` hub: broadcast, disconnect, auth
- web handlers: `httptest` + рендер шаблонів
- e2e-smoke: Go-WS-клієнт до `httptest`-сервера, подія після `POST /api/bots`

## Дрібні відкриті питання
1. Back-compat `cmd/app` — лишаємо (підтверджено).
2. Графіки — uPlot в `embed` (підтверджено).
3. Pair universe — whitelist + `list_symbols` (підтверджено).

## Статус виконання

### Фаза A — ізоляція капіталу (база) — ВИКОНАНО
- [x] `internal/wallet`: `Ledger` з free/locked, cost basis, realized/unrealized, fees; конкурентно-безпечний; TDD
- [x] `internal/strategy`: інтерфейс `Strategy`, типи `Market/Fill/OrderView`, `Broker`
- [x] `internal/strategy/grid`: grid-стратегія на базі `Ledger`, counter-ордери, округлення за фільтрами; TDD
- [x] `internal/core`: `Bot` — життєвий цикл, tick-loop, `TickOnce`, `OnFill`, `Status`; TDD (+race)
- [x] побічно виправлено float-баг округлення step у `exchange/filters.go`

### Наступне — Фаза B
- [x] `BotManager` (мульти-бот, резервація бюджетів, Stop/StopAll, List)
- [x] `internal/api` HTTP control API (health/budget/bots/emergency-stop) + httptest
- [x] `internal/exec`: `ExchangeBroker`, `TickerMarket`, `SymbolPrice`, реєстр стратегій
- [x] `cmd/gullveigd`: демон — config→client→manager→API→HTTP, graceful shutdown
- [x] інтеграційний тест повного стеку (API→manager→core→grid→broker→mock exchange)
- [x] fill-sync: `ExchangeBroker` відстежує ордери й полить `PollEvents`; `Manager.RunSync` маршрутизує fill→`OnFill`, cancel→`OnCancel`; grid звільняє кошти на cancel; e2e-тест
- [x] SQLite-персистентність (`modernc.org/sqlite`): `internal/store` (bots/trades), інтеграція в `Manager` (SaveBot/DeleteBot/SaveTrade) і демон
- [ ] міграція `cmd/app` на `core.Bot` (зберегти back-compat)

### Далі — Фаза B+ (веб) та C/D
- [x] `events` pub/sub + ring buffer (TDD)
- [x] `internal/web`: WebSocket hub (стрім JSON подій) + дашборд (server-rendered HTML, embed) + live-фід
- [x] API публікує `bot.started`/`bot.stopped`/`risk.emergency_stop`; демон публікує `budget` кожні 5с
- [x] uPlot-графік (reserved/available over time) + HTMX-фрагменти (`/ui/bots` start/stop, `/ui/emergency-stop`) з тестами
- [x] `market` analytics (volatility/ATR/trend/range/volume) + real-klines backtest; exchange `GetKlines`; API `/symbols`, `/market/stats`, `/klines`, `/backtest`; MCP `list_symbols`, `get_market_stats`, `get_klines`, `backtest_grid`
- [x] `gullveig-mcp` (stdio MCP bridge) + `report_decision` → `/agent/decision`; tools: start_bot, stop_bot, list_bots, get_bot_status, get_budget, emergency_stop, report_decision
- [x] guardrails (maxBots/maxPerBot/maxTotalPct), kill switch (Halt/Resume/EmergencyStop + /resume + UI button), audit log (SQLite `audit` + manager hooks), live-gate (`--allow-live`)
- [x] `AGENT_PLAYBOOK.md` — операційний плейбук агента (вибір пар через get_market_stats, валідація через backtest_grid, report_decision → start_bot, моніторинг, kill switch)

### Розширення (виконано)
- [x] SQLite `equity`: таблиця + `SaveEquity/ListEquity`; періодичні снапшоти в `syncOnce`
- [x] авто-drawdown breaker (`globalMaxDrawdownPct`) → Halt + StopAll + audit
- [x] `maxPairExposure` guardrail
- [x] `PATCH /bots/{id}` + `manager.Update` + MCP `update_bot_params`
- [x] `GET /portfolio`, `GET /pnl` + MCP `get_portfolio`
- [x] `GET/PUT /settings/risk` + MCP `get_risk_limits`/`set_risk_limits`
- [x] bearer-token auth (`RequireToken` middleware, `-token`, токен у WS/HTMX через `?token=`)
- [x] дашборд: net worth / realized / unrealized
- [x] ендпоінт `GET /bots/{id}/equity` (дані з SQLite `equity`)
- [x] персистентність лімітів: таблиця `settings` (daemon load/save, API PUT зберігає)
- [x] dry-run режим (`-dry-run` + `DryRunBroker`, без реальних ордерів); CI крок coverage (інформативний)
- [x] UI-екрани: **Markets** (vol/ATR/trend/range), **Backtest** (форма+метрики), **Settings** (ліміти, з персистентністю), **Bot detail** (метрики + uPlot equity-графік), спільна навігація
- [x] Playwright: додано тест навігації Markets/Settings/Backtest (3/3)
- [x] `/api/*` аліас (root-роути лишено для back-compat), `Mount` у api + тест
- [x] твердий coverage-gate у CI (поріг 55%)
- [x] спред у аналітиці: `exchange.GetBestBidAsk` (Binance bookTicker + Mock), `market.SpreadPct`, колонка на Markets
- [x] live-confirmation handshake: у `mode: live` демон стартує halted, потрібен явний `POST /resume`
- [x] усунено дублювання: `cmd/app` — тонка обгортка над `manager`+`core`; видалено легасі-пакети `trader`/`order`/`pnl`/`risk` (+їх тести) і dead `CreateCounterOrder`; спільний `internal/persist` адаптер
- [x] reconciliation: `Manager.ExpectedBalances` (Σledger + нерозподілене) vs реальний акаунт; `GET /reconcile`; фонова перевірка кожні 30с з логом drift + подія `reconcile`
- [x] соак-прогін на Binance testnet (≈150с): reconcile — **0 drift** (після філу теж точно), equity 8→33, trades 9→10, **0 warn/error**; graceful shutdown → БД очищено, свіжий старт: **0 orphan-ордерів**

### План завершено
Усі пункти A–F та розширення (equity/breaker/portfolio/update/risk/auth/dry-run/UI/api-prefix/coverage/spread/live-handshake/dedup/reconciliation/soak) виконані. Відкритих задач немає.

### Research: методи прибутку (causal, без lookahead)
- Додано `backtest.RunGrid` — симулятор на **реальній** `strategy.Grid` (ад'ясентні виходи, fees) + `cmd/research` (пагінація історії, walk-forward, alpha vs buy&hold, causal-гейти з трейлінг-тренду/ATR).
- Дані: ETHUSDT+BTCUSDT, 1h, ~250 днів (60+ вікон), maker 0.075% / taker 0.1%.
- **Висновок (causal):** жоден grid-варіант не має додатньої альфи; «прибуток» = бета (лонг). Always-on grid — збиток і мінус-альфа. Uptrend/regime-гейти прибирають частину збитків, але не створюють стійкого edge (з lookahead було +alpha — артефакт).
- Висновок: не деплоїти grid як «маркет-мейкінг» на споті з цими комісіями. Потрібен market-neutral (pairs/stat-arb) або сильніший causal-сигнал.
- **Pairs/stat-arb (causal z-score, rolling beta):** на реальних ETH/BTC 1h (~250д):
  - при fee 0.05%/leg — нестабільно (більшість параметрів збиткові; +6.46% був overfit);
  - при fee 0.02%/leg (фʼючерсний maker), lookback≈100: **+14…+26% net, Sharpe до 1.64, DD ~12%** (entryZ 1.5–2.5 стабільно додатні); lookback=150 — відʼємний.
  - Висновок: stat-arb життєздатний **лише на низьких комісіях** (фʼючерси/марджин) і потребує walk-forward; funding/slippage ще не враховано.

### A. Paper forward (без ключів) + D. розширена валідація
- `futures.PaperBroker`: реальні klines + паперові позиції/avgEntry/realized/unrealized/fees, персистентність (JSON atomic); `cmd/pairs -paper` (equity CSV, `-fee` taker/maker).
- `pairs.Run`: додано funding-drag (`FundingRatePerBar`); `Runner.Adopt` (відновлення позиції після рестарту).
- `cmd/pairswf`: кілька пар, fee-чутливість, funding, rolling IS-opt→OOS.
- Результати (causal, ~250д, train1500/test750):
  - **ETH/BTC** fee 0.02%: compound **+10.2%** (4/6 фолдів, Sharpe 0.55); з funding +7.45%; fee 0.04% ~0/−2.5%.
  - **SOL/BTC, ETH/SOL**: глибоко негативні (edge pair-specific, не узагальнюється).
  - Висновок: кандидат лише ETH/BTC за низьких fees/funding; решта пар не працює.

### Тестування (розширено)
- [x] авто-restart ботів із БД (`StartRequest.ID` + `bumpSeq`, daemon `restoreBots`) + тест
- [x] fake-Binance (httptest): GetTicker/Filters/Klines/Account/OpenOrders/Place/GetOrder
- [x] MCP in-process тест (`tools/list` = 11 інструментів + виклики report_decision/start_bot/list_bots)
- [x] Playwright e2e (завантаження дашборду, старт бота через HTMX, emergency stop); htmx/uPlot вендорено в `embed`
- [x] покриття ≈ 61.3%, 192 тести; CI: `go test -race` + окремий Playwright job

### Приймання на реальному Binance testnet (пройдено)
Дата: 2026-12-11. Акаунт testnet: 10000 USDT + 1 ETH.
- [x] bootstrap акаунта, `/health`, `/budget`, `/symbols`
- [x] реальні klines: `/market/stats` (ETH ~1445, ATR ~14), `/backtest`
- [x] `start_bot` → **5 реальних ордерів** на біржі; DB `bots` + `audit bot.started`
- [x] fill-sync → рядки в `trades` (SQLite)
- [x] `emergency-stop` → halted, бюджет звільнено, **0 ордерів**, `audit bot.stopped`; `/resume` працює
- [x] crash-restore (kill -9 → restart): orphan-очищення + відновлення бота без дублювання
- [x] graceful shutdown → усі ордери скасовано, DB очищено
- [x] live-gate: `mode: live` без `--allow-live` → відмова старту

**Знайдені й виправлені під час приймання баги:**
- [x] `Bot.Stop` не скасовував ордери на біржі → додано `Strategy.CancelAll` (grid), виклик у `Bot.Stop`
- [x] несинхронізована мапа `Grid.orders` + гонка `RunSync`↔`CancelAll` (лишався orphan) → мʼютекс + `stopped`-флаг
- [x] startup orphan-очищення ордерів перед restore (уникнення подвійної експозиції)


### Довга agent-managed сесія на spot testnet (3 години, 2026-12-15)
Акаунт: ~9708 USDT + 1.20 ETH; ETH ~1403. Decision: `cmd/agentsim` (MCP in-process → `mcpserver` → daemon) duration=3h, review=30m, sample=2m; артефакти `/tmp/opencode/agent3h{,_run}`.
- [x] 86 семплів equity (кожні 2 хв), 4 покоління ботів (bot-1..bot-4), 29 реальних філів (18 BUY / 11 SELL; 0.18 ETH куплено, 0.11 продано; оборот ≈ $402.6)
- [x] re-center за рішенням агента (поріг ≥0.4% від центру): 14:23 −0.96%, 14:53 +0.50%, 15:23 −0.97%; о 13:23/13:53 ціна в межах ±0.4% → без дій
- [x] `report_decision` + decisions.log (5 записів), audit: bot.started/stopped ×4, risk.halt
- [x] фінал: `emergency_stop` успішний; graceful shutdown; рестарт демона → **0 orphan-ордерів**; DB bots=0
- [x] результати: акаунт 9708.10 USDT + 1.20 ETH → 9611.00 USDT + 1.27 ETH; ETH 1403.58→1388.36 (−1.08%)
  - загальна зміна вартості: **−$18.19 (−0.16%)**, пасивний hold дав би −$18.26 → **gross alpha +$0.08**
  - змодельовані комісії 0.1%: $0.40 (testnet комісій не брав; звідси фінальний quoteDrift ≈ +$0.42, baseDrift 0) → **net alpha ≈ −$0.32** (≈ беззбитково/мінус, як і прогнозувало дослідження grid)
  - max drawdown бюджету бота (300 USDT + 0.15 ETH): 1.10%; range netWorth 505.17…510.79
- [x] транзієнтні reconcile-попередження під час виконання: лаг філів 1–2 лоти (±$14–28 / ±0.01–0.02 ETH); вікно `Manager.Stop` (244.73/0.19) виправлено — ledger лишається в очікуваних балансах до атомарного поглинання (+ тест `TestExpectedBalancesContinuousDuringStop`)

### Прогнозування (режим/волатильність/напрямок) + новини з публічних RSS
**Phase 1/3 — `internal/forecast`, `cmd/forecast`:**
- Causal `Analyze`/`Series`: ATR, realized vol, EWMA vol forecast, vol percentile, trend z-score, режим (`range/low_vol/high_vol/trend_up/trend_down`), `gridViable`, `suggestedStep/PriceRange`, слабкий momentum-напрямок + `reason`; тести на відсутність lookahead (`Series[i] == Analyze(prefix)`).
- `EvaluateGridFilter`: вікна по 200 барів, прогноз лише з попереднього контексту (200 барів), порівняння adaptive-grid завжди vs фільтр режиму (mainnet 1h, 6000 барів, fee 0.1%, бюджет 1000 quote + 0.5 base):
  - ETHUSDT (2222.75→1390.50, −37.44%): always profit −1457.31 / hold −565.91 / alpha −891.41 / fills 10832 / maxDD 24.27%; filtered profit −965.87 / alpha −399.96 / fills 5871 / maxDD 24.27% (14 traded із 29, 15 skip) → фільтр суттєво зменшує збиток і оборот.
  - BTCUSDT (72347→45134, −37.62%): always profit −17256.15 / alpha +329.41 / maxDD 32.44% / fills 7845; filtered profit −12566.15 / alpha **+5019.42** / maxDD **19.88%** / fills 3951 (13 traded, 16 skip) → фільтр різко зменшує drawdown і покращує alpha.
  - Висновок: прогноз режиму/волатильності корисний як **risk-фільтр** (пауза grid у тренді/високій волатильності), а не як джерело альфи; grid навіть з фільтром залишається збитковим на трендовому ринку з taker-fee.
- `EvaluateDirection`: rolling IS-opt→OOS (train 1500/test 750, довгі lookbacks 6..168, momentum/reversion, long/flat, fee 0.1%):
  - ETH: OOS compound −25.37% vs buy&hold −15.49% (alpha −9.88%, win folds 1/6).
  - BTC: OOS compound −23.55% vs buy&hold −27.84% (alpha +4.30%, win folds 1/6).
  - Висновок: напрямковий прогноз на 1h OHLCV ненадійний; не деплоїти як самостійний сигнал (лише як слабкий контекст).

**Phase 2 — `internal/news`, `cmd/news`:**
- Публічні RSS (перевірені, без ключів): Cointelegraph `https://cointelegraph.com/rss`, Decrypt `https://decrypt.co/feed`, CryptoSlate `https://cryptoslate.com/feed/`, The Block `https://www.theblock.co/rss.xml`, Bitcoin Magazine `https://bitcoinmagazine.com/feed`, AMBCrypto `https://ambcrypto.com/feed/`, BeInCrypto `https://beincrypto.com/feed/`, CryptoNews `https://cryptonews.com/news/feed/`. CoinDesk (`/arc/outboundfeeds/rss/`, `/feed`) віддає HTTP 429 — виключено.
- RSS 2.0 + Atom парсер (encoding/xml, HTML cleanup, dates, dedup нормалізованих посилань, паралельний fetch із частковими помилками), офлайн sentiment-лексикон з negation + події (hack/regulation/etf/listing/macro/adoption/upgrade) + символи (BTC/ETH/SOL/...), кеш-сервіс (TTL 5m), персистентність JSON (`-store`, merge/dedup).
- `cmd/news -symbol ETHUSDT -hours 24 -study [-json] [-store path]`: causal event study (вхід на open першого бару з OpenTime ≥ publishedAt, net = напрямок − 2*fee; bearish = short).
- Живий знімок (2026-12-15): 102 статті за 24h з 8 джерел, ETH relevant 11 → score −0.096 neutral (market −0.148), events adoption/hack/listing/upgrade; 1h event study: h=1 n=143 (bullish avg net −0.64%, bearish −0.15%), h=4 n=115, h=24 n=50 (bearish avg +2.30% на 14 подіях, але дуже мала вибірка); directional hit h1 ~38%, h4 ~45%, h24 ~52% — **статистично незначущо, не деплоїти**; потрібне накопичення історії через `-store`.
- MCP/API інтеграція: `GET /market/forecast`, `GET /news/sentiment`; MCP tools `get_market_forecast`, `get_news_sentiment`; `cmd/agentsim` тепер використовує обидва: пауза/стоп при `!forecast.gridViable` або news risk-off (score ≤ −0.35, relevant>0), rationale містить режим/напрямок/новини, `priceRange` береться з forecast. Dry-run смоук 45s: 1 бот, обидва інструменти відпрацювали.

### Довгий causal forward-тест прогнозу/новин (2026-12-15/16)
Команда: `cmd/forecastfw` (коміт `4588729`), 8h wall (~6h45m даних, 17:43→00:38 UTC), ETH/BTC/SOL, 15m, horizon=4 бари (1h), fee 0.1%, news horizon=4, news window 24h; артефакти `/tmp/opencode/forecast_fw/`.
- [x] 84 прогнози (по 28 на символ), **72 оцінено** (останні 12 ще в горизонті); 84 news-снапшоти, 72 оцінено; 189 статей у store, RSS працював з періодичними поодинокими помилками (0–2 фіди).
- **Режим/volatility:** 80/84 прогнозів `high_vol` → `gridViable=false`; лише 4 (ETH наприкінці) `range/viable`, але вони ще не встигли оцінитись. Реальний ринок ці 7 год падав (середній 1h return −0.263%). Фільтр тримав grid на паузі; контрфактична симуляція grid дала avg alpha **−0.068 USDT/вікно** (avg profit −8.08 проти hold −8.01, 24/72 wins) → пауза уникала невеликого негативу, але й не дала заробити.
- **Волатильність:** прогноз mean 0.430%/бар vs реалізована (stdev за 4 бари) 0.320%/бар, MAE 0.196п.п., Pearson corr **−0.19** → поточна EWMA-модель не калібрована для 15m/горизонту 1h (потрібен інший таргет/калібрування).
- **Напрямок:** hit 18/54 = **33.3%** (up 16/50, down 2/4; high score ≥0.5: 2/12 = 16.7%, low score <0.5: 16/42 = 38.1%; реагував переважно up у падаючому ринку) → напрямковий сигнал підтверджено не працює; не торгувати.
- **Новини:** 44 applicable/72; разом 22/44 = 50% hit. Bullish 8/24 (33%, net −0.436%/угоду після 0.2% fee), bearish 14/20 (70%, але net +0.016% — фактично нуль; BTC bearish 70% hits, ETH усі neutral, SOL постійно bullish +0.202 → 33% hits). Score vs 1h return corr −0.07. Article-level event study (store 189+ статей, 1h bars, n=214 на h1): bullish 31.6% hit / −0.41% net, bearish 37.1% / −0.17%; h4: bullish 23.5% / −0.82%, bearish 47.3% / +0.06% → **news-сигнал поки не має підтвердженої альфи**, потрібне накопичення історії та кращий скоринг.
- **Довгі історичні прогони** (`cmd/forecast`, 4 символи ETH/BTC/SOL/BNB):
  - 1h 10000 барів (~416д): ETH alpha −1202→−614 (fills 19296→6417); BTC maxDD 32.4→19.9% (alpha 6453→3881); SOL alpha −295→−290, maxDD 12.4→9.7%; **BNB profit −1029→+53.6, alpha −732→+351, maxDD 26.5→8.2%**.
  - 4h 5000 барів (~833д): **BTC profit −8906→+7422, alpha 972→+17299, maxDD 41→22.6%**; ETH/SOL/BNB суттєво менші збитки/оборот.
  - Directional walk-forward залишається слабким (1–4/6–11 фолдів, ETH 4h +2.0% alpha, решта негативна).
- **Висновок:** прогноз працює як **defensive regime/risk-фільтр** (менші просадки/оборот; на окремих символах/TF виходить у плюс OOS), але не як напрямкова альфа; live 15m-тест підтвердив, що фільтр може стояти в паузі весь selloff. News і direction ще не готові до грошей; наступне — калібрування vol-прогнозу, дедуплікація news-снапшотів, довший (дні/тижні) збір і перевірка на кількох режимах.

### 24-годинний forward-тест (15m + 1h, 4 символи, calibrated vol, dedup news, resume)
Запуск: 2026-12-16 10:08 → 2026-12-17 10:08 UTC; ETH/BTC/SOL/BNB; `forecastfw` з persisted `state.json`, RSS кожні 5 хв; артефакти `/tmp/opencode/forecast_fw_24h_15m/`, `/tmp/opencode/forecast_fw_24h_1h/`.
- **15m**: 384 прогнози, 368 оцінено (horizon 4 = 1h); 265 статей у store; news-снапшотів 22 (дедуп по label/Δscore≥0.05; 21 оцінено).
  - Direction: 170/321 = **53.0%** hit (up 93/136=68.4%, down 77/185=41.6%); але безумовно 62.0% 4-барних вікон були додатні, а long-on-up після 2×fee дає **−0.033%/сигнал** (сума −12.2%) → це beta/ринок, не edge; down-сигнал 41.6% і short −0.137%/сигнал.
  - Vol calibration: abs pred 0.233% vs real 0.226% (MAE 0.156п.п., corr 0.06); range pred 0.503% vs real 0.515% (MAE 0.189п.п., corr **0.21**); 1h: abs 0.510 vs 0.548 (corr −0.03), range 1.081 vs 1.100 (corr −0.04) — калібрування середніх точне, але на 24h вибірці кореляція слабка/шумна (на 10k історії range corr 0.47–0.54).
  - Grid counterfactual (avg alpha): viable −0.0513 (n=200) vs nonviable −0.0386 (n=168); high_vol (n=5) avgReturn −1.10%, alpha −0.767 → фільтр рятує від екстремальних вікон, але загалом grid з fee все ще мінусовий; viable-вікна не кращі за nonviable.
  - News: applicable 15, hits 7 (46.7%), avg directional net −0.445% (bullish 1/4, bearish 6/11).
- **1h**: 96 прогнозів, 80 оцінено (horizon 4 = 4h); news-снапшотів 21 (19 оцінено).
  - Direction: 19/55 = **34.5%** (down 18/53=34.0%, up 1/2); ринок зростав (71.2% вікон додатні), модель була down-біасною → не працює; long-on-up −0.008%, short-on-down −0.306%/сигнал.
  - Vol: abs pred 0.510 vs real 0.548 (corr −0.03), range pred 1.081 vs 1.100 (corr −0.04).
  - Grid alpha: viable −0.4648 (n=68) vs nonviable −0.4381 (n=12); всі негативні.
  - News: applicable 14, hits 5 (35.7%), avg net −0.753%.
- Article-level event study (265 статей store, 1h bars, n=259 на h1): bullish h1 −0.41%/hit 38.6%, bearish −0.37%/hit 28.2%; h4 bullish −0.60%/40.4%, bearish −0.52%/39.1%; h24 bearish +1.07%/56.8% (n=44, мала вибірка), bullish h24 −2.24%/10%. News-сигнал не має стійкого короткострокового edge.
- RSS: періодичні поодинокі помилки фідів (0–2), обидва процеси завершились exit 0; state/resume перевірено тестом і smoke.
- **Висновок 24h:** calibrated vol дає правильні середні (abs/range), але короткострокова кореляція нестабільна; напрямковий сигнал і news не мають підтвердженої альфи; regime-фільтр корисний лише як defensive (пропускає high_vol/trend), але навіть viable-вікна grid з fee мінусові. Потрібні: довший збір (тижні) + інші таргети/фічі для напрямку (напр. mean-reversion у trend_down, фільтр за режимом), maker-виконання/нижчі fee, news-скоринг по подіях/силі.

### Observability UI/backend (P0–P3)
- Backend: `internal/observability` (Tracker reconcile/alerts + cooldown, ForwardRegistry, Notifier webhook/Telegram, TailFile); manager `RiskStatus`/`Status()`; store `decisions` table + `ListEquityTotals`.
- API: `/status`, `/metrics` (Prometheus), `/audit`, `/trades`, `/equity/totals`, `/decisions`, `/forward` + `POST /forward/{name}`; MCP tools `get_status/get_reconcile/get_audit/get_trades/get_equity/get_decisions`.
- Auth: `?token=` on GET exchanged for HttpOnly SameSite=Strict cookie + redirect (no token in URL/history); Bearer header for API; cookie for UI/WS; cross-origin mutating requests & WS upgrades rejected.
- UI: shared status panel on every page via HTMX polling (`/ui/status`: health, HALTED banner, budget/risk/drawdown usage, reconcile drift, recent alerts); bot table polls every 5s with ticks/last error; dashboard WS status + auto-reconnect + colored event feed; pages `/obs/forecast`, `/obs/history`, `/obs/trades`, `/obs/audit`, `/obs/decisions`, `/obs/alerts`, `/obs/logs`; bot detail ticks/errors; responsive CSS.
- Daemon: reconcile records tracker + drift/error alerts, kill-switch transition alerts, stale forward-run alerts, optional webhook/Telegram notifier; `forecastfw -daemon-url/-run-name` pushes summary; webdemo/e2e token server.
- Tests: observability package, API status/metrics/history/forward/auth cookie+CSRF, store/manager snapshots, web pages/status/polling/WS origin, mcpserver/mcpbridge tools; Playwright 6/6 (observability pages, WS reconnect, token cookie flow). Daemon dry-run smoke validated `/`, `/ui/status`, `/obs/*`, `/status`, `/metrics`, forward push with token.

### Agent action tracing (P0–P2)
- Storage: `decisions` extended with `agent/session` (migration via ALTER TABLE); new `agent_actions` table (agent, session, decision_id, tool, args, result, error, duration_ms, mutating).
- API: `report_decision` returns `{id}` and persists agent/session + audit `agent.decision`; `POST /agent/actions` traces tool calls (mutating without decision_id raises `agent_action_without_decision` alert); `GET /agent/actions?decision_id=&limit=`; events `agent.action`/`agent.tool` carry decisionId/agent; mutating API handlers propagate `X-Decision-ID` from context into bot/risk events.
- MCP: `mcpserver` wraps every tool call (best-effort async/sync trace to daemon, args sanitized, result/error/duration), resolves agent/session from `Options` or args, extracts decision_id or falls back to last decision in session (10m), remembers report_decision id; `report_decision` returns id; mutating tools accept `decision_id`; new `get_agent_actions`; `gullveig-mcp` flags `-agent/-session/-token`; `agentsim` uses options Agent=agentsim + session and passes decision_id to stop/start/emergency_stop.
- UI: `/obs/agent` unified timeline (decision/tool/audit/trade) with decision filter and JSON export; `/obs/decisions` shows id/agent/trace link; status panel shows recent agent decisions; webdemo demo data + e2e Agent page assertions.
- Tests: store decisions/actions, API decision id/actions/alert, mcpbridge token/tracing, mcpserver linked start_bot trace, web timeline/filter/export; smoke daemon+agentsim confirmed agent/session + decision_id linkage in `/decisions`, `/agent/actions`, `/obs/agent`.

### Все-в-одному: UI + вбудований OpenCode чат + стратегії
- `internal/chat`: типи/сервіс чату (Status/Bootstrap/Prompt single-flight/Stop/SetModel/ReplyPermission); `internal/opencode`: менеджер `opencode serve` на loopback (адаптований з WorkOverlord), workspace `.gullveig-chat/` у директорії запуску, генерований `.opencode/opencode.jsonc` з агентом `gullveig-trader` та remote MCP `http://127.0.0.1:18090/mcp`, `.gullveig-session.json` (відновлення сесії по workspace), permissions: MCP tools + workspace, без ключів.
- Демон: `-chat-dir`, `-chat-disabled`, `-opencode-bin`; `/mcp` StreamableHTTP (mcp-go) з тими самими tools (агент `ui-chat`); `/api/chat/*` SSE API; старт друкує UI/MCP/Chat адреси без автовідкриття браузера; graceful stop OpenCode перед HTTP сервером.
- UI: плаваюча Chat-панель на всіх сторінках (`chat.js`: bootstrap/history, streaming delta, tool-картки, permissions, Stop, model select, localStorage open state); e2e webdemo демо-бекенд.
- Стратегії: `dca` (DCA+TP), `momentum` (long/flat SMA), `grid_guarded` (grid з tick-history trend/vol guard); `exec.Strategies()`/`StrategyCatalog()`, `GET /strategies`, MCP `list_strategies`, селектор стратегії та параметрів у формі старту.
- Перевірено: реальний `opencode` (v2.2.7) + демон `-dry-run` → `/api/chat/bootstrap` створив сесію/конфіг, чат-промпт викликав `gullveig_get_status` (trace `Agent=ui-chat` у `/agent/actions`), другий промпт через `report_decision` + `start_bot` з `decision_id=1` (action linked, decision persisted); після рестарту демона сесія та історія повідомлень відновилися; e2e 8/8.

### UI polish: metrics bar, PnL, trade log, rich bot page, chat markdown
- Metrics bar: окремий виділений рядок `.metrics-bar` під nav (Reserved, Available, Bots equity, Total PnL+Return %, Realized, Unrealized, Fees, Bots); прибрано inline-метрики з header.
- PnL: `Ledger.InitialWorth` + `Portfolio.{InitialWorth,TotalPnL,ReturnPct,Fees}`; TotalPnL = netWorth − initialWorth = realized + unrealized − fees; колонки PnL/Return в таблиці ботів, картки в статусі, метрики `gullveig_total_pnl`/`gullveig_fees`.
- Trade log: `enrichTrades` (running position/avg entry/realized/cumulative PnL, buy/sell highlighting) на `/obs/trades` (stats cards, bot filter, win rate) та на сторінці бота.
- Bot detail `/ui/bots/{id}`: розширені stats/PnL/fees/trades/win rate, open orders + strategy state (raw JSON), per-bot trade log + audit, auto-refresh partial `/ui/bots/{id}/live` (5с) та equity-графік (5с); зупинені боти архівуються (`SaveBot status=stopped`, `GetBot`, `FirstLastEquity`) і лишаються доступними на `/ui/bots/{id}`.
- Chat markdown: вендорено `marked.min.js` + `purify.min.js` у static; assistant-повідомлення рендеряться через sanitize(marked.parse) (стрім + історія), CSS для списків/коду/таблиць/посилань; user-текст лишається escaped.
- Тести: Go (enrich/stats, rich/archived bot, metrics bar, store archive) + Playwright 10/10 (metrics bar, bot detail PnL/trade log, chat markdown strong/code/pre, інші).

### Chat inline compact tool segments
- `chat.MessagePart` (`text` | `tool`) + ordered `Message.Parts` (kept `Text`/`Tools` for back-compat); `opencode.Messages` builds Parts in content order from OpenCode assistant content (text/tool/reasoning-skip), preserving interleaved text → tool → text; tests.
- `chat.js` rewritten around ordered `segments`: delta merges into text segments, tool events upsert by id at current position (dedupe running/done/duplicate running), render segments in order (markdown text + compact tool runs between them, no more appended `.chat-tools` wall).
- Compact UI: strip `gullveig_` prefix, icon status (✓/✗/…), 3+ consecutive calls collapsed in `<details>` summary (`N tool calls · ✓ · ✗`), errors red + auto-open; CSS for runs/tool icons/pulse; history uses `parts` with fallback to old text/tools.
- Demo backend streams interleaved text → duplicate running get_status → 4 tool calls (one error) → text with markdown, and stores matching Parts. E2E checks inline order (`text → tool-run → text`), dedupe, grouping summary, error auto-open, markdown, and order after reload; Go tests Parts order with real OpenCode content shape; Playwright 10/10, go test -race green.

### Beginner-friendly Overview redesign (English UI)
- Backend: `strategy.Describer` (Describe for grid/guarded grid/dca/momentum) + `strategy.OpenOrders(state)`; `core.Bot.Describe`; API bot views include `statusText`/`openOrders`; `GET /chart-data?symbol&interval&limit` returns normalized candles, symbol trades and open order price levels; web dashboard data adds strategy title/text, status text, openOrders; `/ui/overview` live partial.
- New `/` Overview: status banner (active/paused/idle), 3 big metrics (Total PnL, In bots, Free to use), bot cards (plain description + "Now: …" + PnL/return + stop/details), live market chart (pair chips, add pair, 1m/5m/15m/1h, price + buy/sell scatter markers + dashed open-order levels via uPlot hook, auto-refresh 15s, price/change quote), Results card (Total profit first; detailed value/starting/realized/unrealized/fees behind Show details, updated via `/api/portfolio`), Recent activity (humanized trades/decisions feed), collapsible System health (`#obs-status`).
- Start wizard (4 presets, pair/budget, advanced params under Advanced settings), all actions delegated JS (`overview.js`) with htmx overview polling 5s/refresh on actions.
- Navigation simplified: primary Overview/Market/Results; all expert pages under collapsed **Pro tools ▾**; system health collapsed; old URLs preserved; chat texts English.
- Tests: Go strategy Describe/OpenOrders, chart-data API, new overview metrics/live partial; Playwright rewritten 10/10 (overview, wizard presets/start/stop/resume, pro navigation, chart canvas/markers/orders/activity, token flow, chat, bot detail).

### Chat newest-first/design, chart auto-fit, restored grid protection
- Chat: `chat.js` tracks auto-follow; panel opens on the newest message (after bootstrap, reload and reopen using rAF + delayed scroll), stops following when scrolled up and shows a `↓ Latest` button; modern panel design (header avatar/status/model, bubbles with avatars/timestamps, code blocks with Copy, modern composer/auto-grow textarea, responsive fullscreen on mobile). Tests assert newest scroll, reopen/reload, Latest button and modern chrome.
- Chart: `overview.js` adds `50/100/200/All` visible bars, taller responsive canvas (400px desktop / 300px mobile), padded Y auto-fit on visible prices/markers (order lines outside view are skipped), wheel zoom, drag pan, double-click reset, `Auto-fit` button + hint; keeps markers/order levels and preserves manual zoom across 15s refreshes. `index.html` toolbar and CSS updated; e2e verifies padded Y, bars, zoom/pan/reset.
- Grid protection: new `internal/strategy/protection.go` (`GridProtection`, `ProtectionEvent`, defaults matching config) and `GridParams.GridProtection`; `Grid.OnTick` implements recenter on price move, maxLoss drawdown shifts with cooldown, maxShifts pause, resume on significant price move or pauseDuration, ledger preservation and fresh grid placement; `Grid.State()` map includes orders/center/shifts/paused/pauseReason/drawdown; `Describe()` mentions shifts/pause. `GuardedGrid` delegates protection to inner grid and reports guard events too; `strategy.OpenOrders` handles `orders` key. `core.Bot.DrainEvents`; manager sync drains/broadcasts/audits protection events (`SetEventSink`); daemon wires config defaults through `exec.StrategiesWithProtection`, `SetGridDefaults` and event bus; wizard Advanced settings exposes protection fields; MCP `start_bot`/`update_bot_params` and catalog expose protection params; webdemo seeds a protection audit event and Recent activity humanizes grid/guard audit rows.
- Tests: grid protection unit tests (recenter/ledger preservation, maxLoss + cooldown + maxShifts pause + price-move resume, pauseDuration resume, param parsing/defaults/zero disable, guarded delegation); manager event audit/publish; wizard defaults via web; config helper; Playwright 12/12 (chat scroll/design, chart window/auto-fit/zoom/pan/reset, wizard protection fields, protection activity). `go test ./... -race`, `go vet`, `gofmt` green.

### Multi-pair, protection hardening, safety, chat productivity & research tools
- Multi-asset budgets: `manager.NewWithBaseAssets(quote, bases map[string]float64, ...)` keeps independent total/reserved base maps keyed by asset; `Record.BaseAsset` derived from symbol via `utils.ParsePair`; `New(...)` remains as single unnamed-base compatibility wrapper. New APIs: `AvailableBaseAsset`, `ReservedBases`, `BaseBalances` (`AssetBalance{total,reserved,available}`), `ExpectedAssetBalances`; `/api/budget` returns `baseBalances` + `reservedBases`; `/api/status` includes `baseBalances`. Daemon loads free balances for every base asset in `TradableSymbols()`, runs manager on multi-asset budgets, and reconciles quote + every base asset (`observability.AssetReconcile` / `ReconcileStatus.Assets`, API `/reconcile` `assets[]`, status UI per-asset drift; alert lists only drifted assets). Wizard pair `<select>` from configured symbols, dynamic `Base budget (ETH/BTC/…)` label and available coin hint from `/api/budget`. Local `config.yaml` includes `symbols: ["ETHUSDT","BTCUSDT"]`.
- Protection: added `MaxLossPct` (default 10%, effective limit = starting worth * pct; `MaxLoss` fallback when pct=0) in `GridProtection`, parser, state/describe, wizard `w-maxLossPct`, MCP/exec catalog, config `trading.maxLossPct`. Manual recenter: `strategy.ProtectionController`, `Grid.Recenter`, `GuardedGrid.Recenter` (clears guard pause), `core.Bot.Recenter`, `manager.Recenter` (uses current market price, audits/publishes `grid.recentered`), `POST /bots/{id}/recenter`, MCP `recenter_bot`; bot detail structured Protection card (guard/grid pause, pause reason/price, shifts, drawdown/limit, next trigger) + Recenter now button with confirm; activity feed handles `grid.recentered`.
- Alerts: manager `SetAlertSink`; protection events map to alerts (`grid.paused` critical, shifts/guard warnings, resumed/recentered info) wired to observability tracker/notifier in daemon.
- Safety: web template `navBadges` renders mode (`TESTNET/PAPER/LIVE`), auth (`TOKEN AUTH/NO TOKEN`) and listen exposure (`LAN/LAN OPEN`) badges; daemon calls SetMode/SetAuthEnabled/SetListenAddr and logs a warning when no `-token` is set. Confirmations added for stop bot, stronger stop-all text, settings save; backtest form exposes protection fields.
- Chat: optional `chat.SessionResetter` + `Service.Reset`; OpenCode `ResetSession` creates a new session and updates `.gullveig-session.json`; demo backend clears messages; `POST /chat/reset`, chat `↺` New chat button. Token-free context summary (`#chat-context`: bots running, paused count, total PnL) refreshed on open/after prompt; quick prompt chips; per-message copy button; markdown export button; improved permission cards (title/message/resources, Allow once/Allow always/Reject).
- Chart: overlay checkboxes for Orders/Trades persisted in localStorage; chart toggles recompute auto-fit and markers.
- Exports: generic JSON-record-to-CSV handler; `GET /export/trades.csv`, `/export/audit.csv`, `/export/decisions.csv`, `/export/equity.csv`; links on trades/audit/decisions/history pages.
- Backtest/research: `backtest.SimConfig.Protection` passed into real `strategy.Grid`; `RunGrid` calls `OnTick` per candle (deterministic bar time), counts winning/losing sells and protection shifts/pauses/resumes; `RunGridResult` adapts to `backtest.Result` extended with NetWorthEnd/Profit/Fees/MaxDrawdownPct/protection counters; web/API/daemon/webdemo `/backtest` use protected simulation; natural-language backtest fields for protection.
- Tooling: `scripts/smoke.sh` offline webdemo smoke (auth/health/symbols/budget/overview/CSV), `scripts/backup.sh` timestamped DB/chat backup; Makefile `race`, `smoke`, `backup`.
- Tests: manager multi-asset budgets (independent ETH/BTC, insufficient isolation, expected balances, stop absorption), recenter/alert audit/publish, strategy maxLossPct/recenter/guarded recenter, backtest protection events, observability multi-asset reconcile, API recenter/CSV/budget/chat-reset, web mode/auth/LAN badges, protection panel & protection view, wizard maxLossPct/pairs, config maxLossPct; Playwright 14/14 (chat context/quick prompts/reset, wizard BTC pair/base hint/percent fields, badges, chart overlay toggles, backtest/settings safety, bot detail protection+recenter).

### Documentation refresh (current reference)
- `README.md` rewritten as the current reference: architecture, one-command daemon start, flags/security badges, configuration (symbols, maxLossPct, protection), multi-pair budgets/reconcile, strategies & protection behavior, web UI guide, embedded chat/OpenCode, API reference (trading/risk/exports/agent/chat), MCP tools & tracing, protected backtesting/research findings, persistence/backups, testing/smoke.
- `AGENT_PLAYBOOK.md` rewritten for current MCP tools: multi-asset budgets (`baseBalances`), `recenter_bot`, `list_strategies`, forecast/news/status/reconcile/export tools, `report_decision` before every mutating tool, protection-pause handling, recenter/stop/emergency flow, safety/non-goals.
- `config.example.yaml` includes `state.dbFile` and clarified `maxLoss`/`maxLossPct`; `PLAN.md` marked as archived historical plan.

### README screenshots
- Added `docs/screenshots/*.png` generated from offline `cmd/webdemo -screenshots` (rich deterministic demo state): `overview.png`, `wizard.png`, `bot-detail.png`, `chat.png`, `agent-timeline.png`, `overview-mobile.png`.
- Reproducible generation: `e2e/capture-screenshots.cjs` + `scripts/screenshots.sh` (`make screenshots`); Playwright captures Overview (after bot tick/refresh), Start wizard with Advanced protection fields, Bot detail Protection card/equity/trade log, Chat with quick prompt/inline tool segments, Agent timeline, and mobile Overview. Webdemo screenshot mode seeds oscillating candles, trades, decisions, agent actions, audit/protection events and equity history without touching e2e defaults.
- README now has a **Screenshots** section (hero Overview + grid of wizard/bot detail/chat/agent timeline + mobile) and documents `make screenshots`.
- Fixed wizard `Base budget (ETH)` label wrapping (label text wrapped in a single span).

### CI fix (Go toolchain mismatch)
- Root cause of failed GitHub Actions `Coverage`: workflow pinned Go 1.24 while `go.mod` requires Go 1.26.0 (modernc sqlite / mcp-go deps); setup-go installed 1.24, Go auto-downloaded toolchain 1.26.0, and `go test -coverprofile` failed with `go: no such tool "covdata"`.
- Fix: `.github/workflows/ci.yml` both jobs now use `go-version-file: go.mod`; README requirements updated to Go 1.26+. Verified locally with `GOTOOLCHAIN=go1.26.0 go test ./... -coverprofile=...` (56.9% coverage > 55% gate), race/vet/build/e2e green.

### Next-stage P0/P1/P2 implementation (agent wishlist)
- MCP params for all strategies (`momentum`, `dca`, `grid_guarded`) in start_bot/update_bot_params + generic `params`; `backtest_strategy` isolated simulator for all 4 strategies with synthetic regimes (`range/low_vol/high_vol/trend_up/trend_down`), configurable capital, fees and fee-overdraft ledger; portfolio backtest API; web/API backtest migrated to `StrategySimResult`.
- Halt metadata (`HaltInfo` reason/message/actor/time/values) in status/start errors/UI; MCP `resume_trading`/`clear_halt`; API `/resume` reason/actor; safe config risk defaults (pre-populated before YAML unmarshal, explicit 0 disables); audited `UpdateLimits`; `largeFeeUsd` alert; whitelist enforcement in Manager + all entry points; all-asset `get_balances`/`/balances` + untracked assets in reconcile.
- Immutable `run_id`s (manager record, store migrations/backfill, trade/equity run_id), seq bump from stored bots; trade filters/pagination (`run_id/bot/symbol/side/from/to/limit/offset`) in store/API/MCP; fixed `ListEquityTotals` latest-per-run-per-bucket (no duplicate snapshot inflation); gross/net/fees/equity definitions and invariants; range/downsampling equity endpoints; per-trade net PnL in UI.
- MarketBroker + ExchangeBroker/DryRun/Mock/Binance market order support; `FlattenBot`/`FlattenAll`/`EmergencyFlatten` with ledger settlement/trade/audit/alerts; API `/bots/{id}/flatten`, `/close-positions`, `/emergency-flatten`; MCP `flatten_bot`, `close_positions`, `emergency_flatten`; `AllocateBase` + `autoBuyBase` + MCP `allocate_base`.
- Telemetry: strategy `TelemetryProvider` for all strategies, Bot tick timestamps + bounded tick debug log (`GET /bots/{id}/ticks`, MCP `get_bot_ticks`), API bot view full telemetry (position/avg entry/gross/net/unrealized/fees/orders/strategy metrics).
- Hot update `Reconfigurable` for grid/guarded/dca/momentum, `Manager.UpdateHot`, API PATCH hot default with fallback.
- Generic per-bot risk policy (`riskStopLossPct`, `riskTakeProfitPct`, `maxLosingRoundtrips`, `maxExposureQuote`) evaluated in manager sync with flatten/audit/alerts.
- Alert diagnostics: IDs/first-last seen/count/details, ack/ignore API + UI columns; automation package (rules/engine/cooldown/dry-run/actions, daemon 30s loop, API + MCP tools); strategy templates package/API/MCP/daemon persistence; portfolio analytics package/API/MCP; strategy/screenshot docs updated.
- Tests: store equity/filter/run, analytics, automation, backtest all-strategy + fee + portfolio, manager halt/whitelist/hot/flatten/risk/allocation, API templates/analytics/alerts/automation, strategy reconfigure/telemetry; full `go test ./... -race`, vet, Playwright 14/14.

### Waiting for opportunity (watch plans + periodic agent review)
- Added `internal/watch`: persisted `Plan` (symbol/strategy/params/budgets, `Conditions` with regime/ATR/trend/volatility/vol-percentile/range bounds and `confirmChecks` hysteresis, expiry, approval modes `agent_review`/`notify`/`auto`), deterministic `Engine` (30s watcher loop, consecutive-confirmation reset, expiry, start/blocked transitions, events/audit/alerts, SQLite persistence via `watch_plans` setting, `auto` disabled in live mode).
- Added `Scheduler`: rare periodic agent review (default 15 minutes, min 5 minutes, max 96/day), single-flight, retry cooldown for busy/unavailable chat, watch-ready event trigger with minimum gap, persisted state/history (`agent_review` setting), prompt builder requiring explicit `report_decision` (including `action="wait"`) and concrete watch-plan updates, manual `Review now`; prompt wired to embedded OpenCode chat.
- API: `GET/POST /watch-plans`, `GET/PATCH/DELETE /watch-plans/{id}`, `POST /watch-plans/{id}/start`, `GET /agent/review`, `PUT /agent/review/settings`, `POST /agent/review/run?wait=1`.
- MCP: `list_watch_plans`, `create_watch_plan`, `update_watch_plan`, `cancel_watch_plan`, `start_watch_plan`, `get_agent_review_status`, `set_agent_review_settings`, `run_agent_review` (with mutation tracing).
- UI: Overview **Waiting for opportunity** panel listing active/terminal plans with watcher progress, budgets, approval, expiry, `Start now`/`Cancel`, next assistant review and `Review now`; webdemo seeds a demo plan; e2e coverage added.
- Docs: README + `AGENT_PLAYBOOK.md` updated with watch-plan flow, defaults and required agent behavior.
- Tests: watch engine/scheduler unit tests (confirm hysteresis, expiry, approval modes, live-mode auto rejection, single-flight, event gap, max/day, retry, persistence), API endpoints, MCP tools, Playwright suite.

### Desktop two-column overview + shared-session review chat (model visibility & stop)
- Desktop layout: `index.html` wrapped into `.overview-grid` with large main column (`overview-live` + market chart) ≈80% and compact sidebar (`Waiting for opportunity` + `Your results`); activity spans below main; breakpoint 1100px collapses to single column in mobile order main → side → activity; compact sidebar result/watcher styles.
- Chat run model (`internal/chat`): `Run` with source (`user`, `scheduled_review`, `watch_ready_review`, `manual_review`), trigger, session id, pinned model/name, plan ids, timestamps, status (`running/done/stopped/error`), text/tools; `Service.Run` single-flight across manual + automated runs, captures model/session, streams normalized events to local emit + global subscribers, stores bounded history (`chat_runs` setting) and annotates bootstrap messages/review prompts with source/trigger/model/session instead of showing raw scheduled prompts as `You`.
- Scheduler integration: review prompt executes through `chat.Service.Run` (same persistent OpenCode session), `ReviewRequest`/`ReviewResponse`/`ReviewRunInfo` carry source/trigger/model/session/run id, active run visible in `/agent/review`, history records model/session/run status; `ErrReviewStopped` records `stopped`, clears reviewed pending ready plans, schedules next regular review without immediate retry; stale active runs cleared on daemon restart.
- Stop analysis: `POST /api/agent/review/stop` + existing `/chat/stop` call `chat.Service.Stop`, interrupt active run, translate OpenCode interruption into `stopped`/`ErrInterrupted` (not error/done), preserve session; MCP `stop_agent_analysis`; UI Stop analysis in chat composer/banner and Waiting panel.
- Live chat UI/API: global SSE `GET /api/chat/events`, `GET /api/chat/runs`; chat panel shows current model badge, per-run/reply model tag, run banner with source/model/session, scheduled review cards with status/trigger/plans, streaming text/tool cards, stopped state, reload persistence/annotation; model selector affects future runs only.
- Webdemo/e2e: in-memory backend with two models (`Demo Model`, `Demo Pro`), slow interruptible scheduled/manual review streaming, global SSE; new Playwright tests for desktop 2-column/mobile single-column and live review card + pinned model + shared session + stop automatic/manual; 17/17 Playwright passing.

### Observer-only watcher, dismissible plans, scheduler log & global-equity drawdown
- Global drawdown fix (`internal/manager`): added `GlobalEquity`/`EquityAsset` and `computeGlobalEquity` valuing unallocated quote + base assets (via injected `SetPriceProvider`/market fallback with TTL cache) + active bot ledgers, continuous across start/stop/flatten; `syncOnce` checks drawdown even with zero bots, updates peak only from global equity, ignores unpriced snapshots, reports equity/peak/peakAt/quote/baseValue in halt values/audit/message; `Status()` read-only; explicit Resume rebases peak; daemon/webdemo inject price provider. Tests cover stopped/resized bots (no false halt), true loss halt, unpriced base skip, resume rebase and status immutability.
- Watcher role (`internal/watch/watch.go`): observer/safety-only; `Evaluate` never starts bots (legacy `auto` approval normalized to `agent_review`, explicit `StartPlan` only via user/agent); started plans reconciled via `SetBotAlive` and marked `ended` (`endedAt`, `endReason`); `DismissPlan` closes tiles (waiting -> cancelled, dead-bot started -> ended, live bot untouched), dismissed plans hidden from default list (`includeDismissed=1` history); duplicate active symbol+strategy plans rejected; UI show ended/×/Dismiss.
- Structured logging: bounded `watch.Log` persisted in SQLite `watch_log`, shared by watcher/scheduler (`watch.created/conditions/ready/ended/expired/dismissed/started`, `review.queued/started/run_started/done/stopped/error/skipped/settings` with snapshots, context, model/session/run id); API `GET /watch/log?limit=&planId=&event=`; UI collapsible watcher/scheduler log in Waiting panel.
- API/MCP/UI docs: DELETE `/watch-plans/{id}` dismiss semantics (no 409), MCP descriptions and playbook mark watcher observer-only/approval modes/duplicate/dismiss; status page shows managed equity/peak/unpriced; README/AGENT_PLAYBOOK updated.
- Tests: manager global drawdown, watch observer/dismiss/ended/duplicate/log, scheduler logs, API dismiss/history/log; Playwright 17 tests updated for dismiss + log.

### Account-level portfolio statistics in USDT
- Added `internal/portfolio`: persistent baseline (`portfolio_baseline` setting; auto from first priced snapshot, manual or rebase via API/UI/MCP, never silently overwritten), account-level equity history (`portfolio_equity` SQLite table, sampled every 60s or on >=0.5% move, including zero-bot periods), and `Stats` with current total/cash/base assets, baseline, since-start and 24h/7d/30d PnL/return, peak/current/max drawdown, downsampled chart points and period trading summary (realized/fees/winrate via analytics).
- Manager `SetGlobalEquitySink` emits computed managed equity after every sync; daemon wires persistence/baseline/history/trading, webdemo seeds 7-day deterministic history/baseline for e2e/screenshots.
- API: `GET /portfolio/stats`, `GET /portfolio/equity`, `GET/PUT /portfolio/baseline`; MCP `get_portfolio_stats`, `set_portfolio_baseline` (mutating/traced).
- UI: Overview `Your results` redesigned as USDT portfolio card (current value, total profit since start, 24h/7d/30d/since-start selector, sparkline, starting value/date/source, cash/base assets, peak/drawdown, trading summary, Set starting value / Use current as start controls); `/obs/history` adds account-level portfolio chart with period selector and baseline line while retaining legacy bot-equity history.
- Tests: portfolio service tests (baseline/sampling/stats/period/manual/rebase), store history/downsample/prune, API stats/baseline, MCP tools, Playwright portfolio e2e; docs updated; baseline begins from first priced snapshot after upgrade (no exact historical account snapshot existed before).
