package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
)

func newObsWebServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	mgr := newTestManager()
	bus := events.NewBus(20)
	srv := New(mgr, bus)
	srv.SetSymbols([]string{"ETHUSDT"})
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	srv.SetReconcileStatus(func() observability.ReconcileStatus {
		return observability.ReconcileStatus{
			CheckedAt: now, QuoteExpected: 100, QuoteActual: 101.5, BaseExpected: 1, BaseActual: 1,
			QuoteDrift: 1.5, BaseDrift: 0, OK: false,
		}
	})
	srv.SetAlerts(func(limit int) []observability.Alert {
		return []observability.Alert{{Time: now, Severity: observability.SeverityWarning, Type: "reconcile_drift", Message: "quote drift detected"}}
	})
	srv.SetAudit(func(int) ([]store.AuditRecord, error) {
		return []store.AuditRecord{{ID: 1, Actor: "system", Action: "bot.started", Detail: "bot-1", TS: now}}, nil
	})
	srv.SetTrades(func(string, int) ([]store.TradeRecord, error) {
		return []store.TradeRecord{{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 2000, Qty: 0.01, Fee: 0.02, OrderID: "o-1", TS: now}}, nil
	})
	srv.SetDecisions(func(int) ([]store.DecisionRecord, error) {
		return []store.DecisionRecord{{ID: 1, TS: now, Action: "start_bot", Summary: "Start grid", Rationale: "forecast range", Agent: "test-agent", Session: "s1"}}, nil
	})
	srv.SetAgentActions(func(decisionID int64, limit int) ([]store.AgentAction, error) {
		return []store.AgentAction{{ID: 1, TS: now.Add(time.Second), Agent: "test-agent", Session: "s1", DecisionID: 1, Tool: "start_bot", Args: `{"symbol":"ETHUSDT"}`, Result: "started bot bot-1", DurationMS: 5, Mutating: true}}, nil
	})
	srv.SetEquityTotals(func(int) ([]store.EquityTotal, error) {
		return []store.EquityTotal{{Bucket: "2026-12-17T10:00", TS: now, NetWorth: 1000, Realized: 1, Unrealized: 2}}, nil
	})
	srv.SetLogs(func(int) ([]string, error) { return []string{"INFO hello log"}, nil })
	srv.SetForecast(func(_ context.Context, symbol, _ string) (forecast.Forecast, error) {
		return forecast.Forecast{Symbol: symbol, LastPrice: 2000, Regime: forecast.RegimeRange, GridViable: true, Direction: forecast.DirectionFlat, VolForecastPct: 0.4, AbsVolForecastPct: 0.3, RangeForecastPct: 0.7, SuggestedPriceRange: 80, Reason: "reason-text"}, nil
	})
	srv.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{Symbol: symbol, WindowHours: hours, Score: 0.2, Label: news.LabelBullish, Articles: 3, Relevant: 1, Headlines: []news.Headline{{Source: "Demo", Title: "Headline title", Sentiment: 0.2, SentimentLabel: news.LabelBullish, PublishedAt: now}}}, nil
	})
	srv.SetForward(func() []observability.ForwardRun {
		return []observability.ForwardRun{{Name: "15m", UpdatedAt: "2026-12-17T10:00:00Z", ReceivedAt: now, Stale: false, Summary: []byte(`{"forecast":{"overall":{"n":10}}}`)}}
	})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Hub().Close(); ts.Close() })
	return ts, srv
}

func TestStatusPartialShowsHaltedDriftAndAlerts(t *testing.T) {
	ts, srv := newObsWebServer(t)
	// Halt through manager exposed via server: start manager pointer? Use a fresh
	// request after calling status on the existing manager via a direct halt
	// isn't exposed; verify drift/alerts/health first.
	resp, err := http.Get(ts.URL + "/ui/status")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{"Daemon OK", "DRIFT WARN", "quote drift detected", "Budget:", "Recent agent decisions", "Start grid", "/obs/agent?decision=1"} {
		if !strings.Contains(text, want) {
			t.Errorf("status partial missing %q:\n%s", want, text)
		}
	}
	_ = srv
	// Halted banner via direct manager status is covered by using a manager here.
	mgr := newTestManager()
	mgr.Halt()
	srv2 := New(mgr, events.NewBus(10))
	mux := http.NewServeMux()
	srv2.Register(mux)
	ts2 := httptest.NewServer(mux)
	defer ts2.Close()
	defer srv2.Hub().Close()
	resp2, _ := http.Get(ts2.URL + "/ui/status")
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(b2), "TRADING HALTED") {
		t.Errorf("halted banner missing: %s", b2)
	}
}

func TestObservabilityPagesRender(t *testing.T) {
	ts, _ := newObsWebServer(t)
	cases := map[string][]string{
		"/obs/audit":     {"Audit log", "bot.started"},
		"/obs/trades":    {"Trades", "ETHUSDT", "BUY"},
		"/obs/decisions": {"Agent decisions", "Start grid", "forecast range"},
		"/obs/history":   {"Equity history", "2026-12-17T10:00"},
		"/obs/forecast":  {"Market forecast", "range", "Headline title", "reason-text", "15m", "FRESH"},
		"/obs/logs":      {"Daemon log", "INFO hello log"},
		"/obs/alerts":    {"Alerts", "reconcile_drift", "quote drift detected"},
	}
	for path, wants := range cases {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status=%d", path, resp.StatusCode)
		}
		text := string(body)
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("%s missing %q", path, w)
			}
		}
		if !strings.Contains(text, `hx-get="/ui/status"`) {
			t.Errorf("%s missing status polling container", path)
		}
	}
}

func TestDashboardHasOverviewAndPolling(t *testing.T) {
	ts, _ := newObsWebServer(t)
	resp, _ := http.Get(ts.URL + "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{"overview.js", `hx-get="/ui/overview"`, `id="pair-chips"`, `id="activity-list"`, "Live market", "Recent activity", "Pro tools", "System health"} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
}

func TestBotsFragmentHasPollingAndErrors(t *testing.T) {
	ts, mgr, _ := newTestServer(t)
	if _, err := mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, Interval: time.Hour, StartPrice: 2000,
	}); err != nil {
		t.Fatal(err)
	}
	resp, _ := http.Get(ts.URL + "/ui/bots")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{`hx-trigger="every 5s"`, "<th>Ticks</th>", "<th>Last error</th>"} {
		if !strings.Contains(text, want) {
			t.Errorf("bots fragment missing %q", want)
		}
	}
}

func TestWebSocketRejectsCrossOrigin(t *testing.T) {
	ts, _, _ := newTestServer(t)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	hdr := http.Header{"Origin": {"https://evil.example"}}
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr); err == nil {
		t.Fatal("cross-origin websocket should be rejected")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got resp=%v err=%v", resp, err)
	}
}

func TestEnrichTradesAndStats(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	// store returns newest first; chronological sequence: buy 2@100, sell 1@110, buy 1@120, sell 2@130
	tradesNewestFirst := []store.TradeRecord{
		{ID: 4, BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 130, Qty: 2, Fee: 0.26, OrderID: "o4", TS: now.Add(3 * time.Minute)},
		{ID: 3, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 120, Qty: 1, Fee: 0.12, OrderID: "o3", TS: now.Add(2 * time.Minute)},
		{ID: 2, BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 110, Qty: 1, Fee: 0.11, OrderID: "o2", TS: now.Add(time.Minute)},
		{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 100, Qty: 2, Fee: 0.20, OrderID: "o1", TS: now},
	}
	rows := enrichTrades(tradesNewestFirst)
	if len(rows) != 4 {
		t.Fatalf("rows = %d", len(rows))
	}
	// newest row: sell 2@130 after avg ((2*100+1*120)/3=106.6667) -> realized = (130-106.6667)*2 = 46.6667
	latest := rows[0]
	if !approxFloat(latest.Realized, 40) || latest.Position != 0 || !approxFloat(latest.CumulativePnL, 50) {
		t.Fatalf("latest row wrong: %+v", latest)
	}
	// row for sell 1@110 realized +10
	var sell1 tradeLogRow
	for _, r := range rows {
		if r.OrderID == "o2" {
			sell1 = r
		}
	}
	if !approxFloat(sell1.Realized, 10) || sell1.Position != 1 || !approxFloat(sell1.AvgEntry, 100) {
		t.Fatalf("sell1 row wrong: %+v", sell1)
	}
	st := computeTradeStats(rows)
	if st.Count != 4 || st.Buys != 2 || st.Sells != 2 || st.Winners != 2 || st.WinRate != 100 {
		t.Fatalf("stats wrong: %+v", st)
	}
	if !approxFloat(st.Fees, 0.69) {
		t.Fatalf("fees = %v", st.Fees)
	}
}

func approxFloat(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-6
}

func TestBotDetailRichLiveAndArchived(t *testing.T) {
	ts, srv := newObsWebServer(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	srv.SetTrades(func(botID string, limit int) ([]store.TradeRecord, error) {
		return []store.TradeRecord{{ID: 1, BotID: botID, Symbol: "ETHUSDT", Side: "BUY", Price: 100, Qty: 1, Fee: 0.1, OrderID: "o1", TS: now}}, nil
	})
	if _, err := srv.mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", Params: map[string]any{"foo": 1.0}, BudgetQuote: 100, BudgetBase: 1, StartPrice: 2000, Interval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/ui/bots/bot-1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{"Total PnL", "Trade log", "Fees", "Strategy:", `hx-get="/ui/bots/bot-1/live"`} {
		if !strings.Contains(text, want) {
			t.Errorf("bot detail missing %q", want)
		}
	}
	resp, _ = http.Get(ts.URL + "/ui/bots/bot-1/live")
	b2, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b2), "Trade log") || !strings.Contains(string(b2), "Total PnL") {
		t.Fatalf("bot live partial bad: %d %s", resp.StatusCode, b2)
	}

	// Archived bot lookup for stopped/historical bots.
	srv.SetBotArchive(func(id string) (ArchivedBot, bool) {
		if id != "bot-old" {
			return ArchivedBot{}, false
		}
		return ArchivedBot{
			Record: store.BotRecord{ID: "bot-old", Symbol: "ETHUSDT", Strategy: "dca", ParamsJSON: `{"buyQuote":100}`, Status: "stopped", BudgetQuote: 100, BudgetBase: 0, CreatedAt: now},
			First:  &store.EquityRecord{BotID: "bot-old", TS: now, NetWorth: 100},
			Last:   &store.EquityRecord{BotID: "bot-old", TS: now.Add(time.Hour), NetWorth: 105, Realized: 5},
		}, true
	})
	resp, err = http.Get(ts.URL + "/ui/bots/bot-old")
	if err != nil {
		t.Fatal(err)
	}
	b3, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b3), "archived") || !strings.Contains(string(b3), "5.0000") || !strings.Contains(string(b3), `class="pos"`) {
		t.Fatalf("archived bot page bad: %d %s", resp.StatusCode, b3)
	}
	// Trades page should link to bot and include PnL/cumulative columns.
	resp, _ = http.Get(ts.URL + "/obs/trades?bot=bot-old")
	b4, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b4), "Cum PnL") || !strings.Contains(string(b4), `/ui/bots/bot-old`) {
		t.Fatalf("trades page lacks enriched log/link: %s", b4)
	}
}

func TestDashboardMetricsBar(t *testing.T) {
	ts, mgr, _ := newTestServer(t)
	if _, err := mgr.Start(context.Background(), manager.StartRequest{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, BudgetBase: 1, StartPrice: 2000, Interval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	resp, _ := http.Get(ts.URL + "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{`class="big-metrics"`, "Total PnL", "In bots", "Free to use", "Your bots", "ETHUSDT", "Show details", "Total profit now", "Recent activity"} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	headerEnd := strings.Index(text, "</header>")
	metricsPos := strings.Index(text, `class="big-metrics"`)
	if headerEnd < 0 || metricsPos < headerEnd {
		t.Errorf("overview metrics should be after header (headerEnd=%d metricsPos=%d)", headerEnd, metricsPos)
	}
	// Partial used for auto-refresh.
	resp, err := http.Get(ts.URL + "/ui/overview")
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(part), "Your bots") || !strings.Contains(string(part), "Test") && !strings.Contains(string(part), "test") {
		t.Fatalf("overview partial bad: %d", resp.StatusCode)
	}
}

func TestWizardExposesGridProtectionDefaults(t *testing.T) {
	mgr := newTestManager()
	srv := New(mgr, events.NewBus(10))
	srv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	srv.SetGridDefaults(strategy.GridProtection{
		MaxLoss: 75, MaxLossPct: 8, MaxShifts: 4, PauseDuration: 5 * time.Minute,
		PriceChangeThreshold: 0.03, ShiftThresholdMultiplier: 2.5, MinShiftInterval: 30 * time.Second,
	})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	defer func() { srv.Hub().Close(); ts.Close() }()
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{
		`id="w-maxLoss"`, `value="75"`,
		`id="w-maxLossPct"`, `value="8.0"`,
		`value="BTCUSDT"`, `data-base="BTC"`,
		`id="w-maxShifts"`, `value="4"`,
		`id="w-pauseDurationMin"`, `value="5"`,
		`id="w-priceChangeThresholdPct"`, `value="3.00"`,
		`id="w-shiftThresholdMultiplier"`, `value="2.5"`,
		`id="w-minShiftInterval"`, `value="30"`,
		"Max loss before protection", "Auto-fit", `id="window-buttons"`, "chat-latest",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("overview missing %q", want)
		}
	}
}

func TestModeAuthAndListenBadges(t *testing.T) {
	mgr := newTestManager()
	srv := New(mgr, events.NewBus(10))
	srv.SetMode("live")
	srv.SetAuthEnabled(false)
	srv.SetListenAddr(":18090")
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	defer func() { srv.Hub().Close(); ts.Close() }()
	get := func() string {
		resp, err := http.Get(ts.URL + "/")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return string(b)
	}
	body := get()
	for _, want := range []string{"LIVE", "NO TOKEN", "LAN OPEN"} {
		if !strings.Contains(body, want) {
			t.Errorf("live open page missing %q", want)
		}
	}
	srv.SetMode("testnet")
	srv.SetAuthEnabled(true)
	srv.SetListenAddr("127.0.0.1:18090")
	body = get()
	for _, want := range []string{"TESTNET", "TOKEN AUTH"} {
		if !strings.Contains(body, want) {
			t.Errorf("testnet auth page missing %q", want)
		}
	}
	if strings.Contains(body, "LAN OPEN") {
		t.Error("loopback listener should not show LAN OPEN")
	}
}

func TestProtectionViewAndPanel(t *testing.T) {
	view := buildProtectionView(map[string]any{
		"paused": true, "pauseReason": "max_shifts", "pausePrice": 1500.0,
		"shiftsUsed": 2, "maxShifts": 2, "drawdown": 120.0, "maxLoss": 100.0,
		"maxLossPct": 10.0, "center": 1500.0, "price": 1450.0,
		"priceChangeThreshold": 0.003, "pauseDurationSec": 900.0,
	}, "Paused by grid protection")
	if view == nil || !view.Has || !view.Paused || view.ShiftsUsed != 2 || view.MaxShifts != 2 {
		t.Fatalf("protection view = %+v", view)
	}
	if !strings.Contains(view.NextStep, "Recenter now") || !strings.Contains(view.NextStep, "0.30%") {
		t.Fatalf("next step = %q", view.NextStep)
	}
	if guard := buildProtectionView(map[string]any{
		"paused": true, "guardPaused": true, "pauses": 1, "resumes": 0,
		"grid": map[string]any{"shiftsUsed": 0, "maxShifts": 10, "maxLoss": 300.0, "center": 100.0, "price": 100.0},
	}, "Guard paused"); guard == nil || !guard.GuardPaused || !guard.Has {
		t.Fatalf("guard protection view = %+v", guard)
	}

	// Full bot detail page with a real grid strategy exposes the panel + button.
	mgr := manager.New(10000, 10,
		func(string) strategy.Broker { return gridTestBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(name string, b strategy.Broker) (strategy.Strategy, error) {
			if name == "grid" {
				return strategy.NewGrid(b), nil
			}
			return testStrategy{}, nil
		},
	)
	srv := New(mgr, events.NewBus(10))
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	defer func() { srv.Hub().Close(); ts.Close() }()
	if _, err := mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "grid",
		Params:      map[string]any{"priceRange": 100.0, "gridSize": 4.0, "tradeAmount": 0.01, "maxLossPct": 10.0},
		BudgetQuote: 1000, BudgetBase: 1, StartPrice: 2000, Interval: time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/ui/bots/bot-1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{"Protection", "Grid shifts used", "Recenter now", "Grid active"} {
		if !strings.Contains(text, want) {
			t.Errorf("bot detail protection panel missing %q", want)
		}
	}
}

type gridTestBroker struct{}

func (gridTestBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "o-test", nil
}
func (gridTestBroker) Cancel(context.Context, string) error { return nil }
func (gridTestBroker) Filters() exchange.SymbolFilters {
	return exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.0001, MinNotional: 1}
}
