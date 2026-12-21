> **Archived historical plan (Dec 2025).** For the current platform, configuration, UI, API/MCP and testing guide see `README.md` and `AGENT_PLAN.md`.

# ProjectGullveig — План оптимізації

## Контекст
Grid-бот для Binance (Go 1.24). ~1800 LOC, 43 тести, 10MB бінарник.
Стан: компілюється, `go vet` чистий, тести зелені. Мета — стабільність + цінність для портфоліо.

---

## Пріоритет 0 — Критичні баги (P0)

- [x] **P0.1** Nil-deref при помилці `GetBalance`
  - файл: `cmd/app/main.go:175-192`
  - дія: guard на `nil` + `continue`; не читати `.Free` після `err`
  - тест: симулювати помилку клієнта → цикл не падає
- [x] **P0.2** Дубльована перевірка `err` у `grid_trader.go:44-48`
  - дія: прибрати мертвий `if`
- [x] **P0.3** `gofmt` по 6 файлах
  - `config.go`, `mock.go`, `order/manager.go`, `pnl/tracker.go`, `risk/manager.go`, `trader/grid_trader.go`

## Пріоритет 1 — Видалення мертвого коду (P1)

- [x] **P1.1** Видалити `internal/bot/bot.go` (331 рядок, ніде не імпортується)
- [x] **P1.2** Видалити `internal/trader/runner.go` (`Runner`/`RunOnce` не використовуються)
- [x] **P1.3** Видалити `internal/utils/helpers.go` + `retry.go` (заглушки-коментарі)
- [x] **P1.4** Видалити `round()` у `strategy.go` (не викликається)
- критерій: `go build` + `go test` зелені, −380+ рядків

## Пріоритет 2 — Надійність стану (P2)

- [x] **P2.1** Атомарний запис: tmp-файл + `rename`
  - `order/state.go` `persist()`, `pnl/tracker.go` `persist()`
- [x] **P2.2** Обмежити історію PnL (ring buffer / max N), щоб `persist` не ріс O(n)
- [x] **P2.3** (опц.) дебаунс/батчинг запису
- [x] **P2.4** Тести: атомарність, обмеження історії

## Пріоритет 3 — Ефективність API (P3)

- [x] **P3.1** Один `GetAccount` за тік замість двох (base+quote)
  - `exchange`: додати `GetAccount()` → мапа активів
  - `main.go`: читати обидва з одного виклику
- [x] **P3.2** Замінити `go Start` + `time.Sleep(2s)` на channel-сигнал готовності
- [x] **P3.3** (опц.) базовий rate-limit / weight guard

## Пріоритет 4 — Коректність для live (P4, якщо ціль live)

- [x] **P4.1** Завантажити `exchangeInfo`: `tickSize` / `stepSize` / `minNotional` / `LOT_SIZE`
- [x] **P4.2** Округлення ціни/кількості за фільтрами перед `PlaceOrder`
- [x] **P4.3** Прагматично: округлення за step + `FormatFloat(-1)` для точного представлення. Повна міграція на `shopspring/decimal` відкладена (ризик великого рефактору)
- [x] **P4.4** Тести округлення на реальних фільтрах ETHUSDT/BTCUSDT

## Пріоритет 5 — Цінність для портфоліо (P5)

- [x] **P5.1** Backtest-режим: прогін стратегії на історичних klines
- [x] **P5.2** Метрики: win rate, avg profit/cycle, realized vs unrealized, Sharpe
- [x] **P5.3** CI GitHub Actions: `go vet` + `go test` + `gofmt` check
- [x] **P5.4** Інтеграційний тест головного циклу на mock-клієнті
- [x] **P5.5** Config: винести хардкод (файли стану, 15s тік, 60s cooldown) в yaml

## Пріоритет 6 — Дрібниці (P6)

- [x] **P6.1** Виправити друкарську помилку `ShiftThresholdMultipler` → `Multiplier`
- [x] **P6.2** `parseFloat`: повертати помилку замість `-1`
- [x] **P6.3** README: додати розділ архітектури + діаграму

---

## Порядок виконання (рекомендований)

1. **P1** (мертвий код) — швидко, безпечно
2. **P0** (критичні + gofmt)
3. **P2** (надійність стану)
4. **P3** (ефективність API)
5. **P4** (live-коректність) — за потреби
6. **P5** (портфоліо) — за потреби

## Критерії готовності кожного етапу

- `go build ./...` — OK
- `go vet ./...` — чисто
- `go test ./... -count=1` — зелені
- `gofmt -l .` — порожньо
