package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

type noopBroker struct{}

func (noopBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "noop", nil
}
func (noopBroker) Cancel(context.Context, string) error { return nil }
func (noopBroker) Filters() exchange.SymbolFilters      { return exchange.SymbolFilters{} }

type testStrategy struct{}

func (t *testStrategy) Name() string { return "test" }
func (t *testStrategy) Init(context.Context, strategy.Market, map[string]any, *wallet.Ledger) error {
	return nil
}
func (t *testStrategy) OnTick(context.Context, strategy.Market) error { return nil }
func (t *testStrategy) OnFill(context.Context, strategy.Fill) error   { return nil }
func (t *testStrategy) State() any                                    { return nil }

func testServer(t *testing.T, totalQuote, totalBase float64) (*httptest.Server, *manager.Manager) {
	t.Helper()
	mgr := manager.New(totalQuote, totalBase,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, mgr
}

func doJSON(t *testing.T, method, url string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, url, &buf)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	return resp, out
}

func TestHealth(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	resp, _ := doJSON(t, http.MethodGet, ts.URL+"/health", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
}

func TestStartAndListBot(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{
		"symbol": "ETHUSDT", "strategy": "test",
		"budgetQuote": 400.0, "budgetBase": 0.0,
		"intervalSeconds": 3600.0, "startPrice": 2000.0,
	}
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start status = %d, body=%v", resp.StatusCode, out)
	}
	if out["id"] == nil {
		t.Fatalf("expected id in response: %v", out)
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/bots", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	bots, _ := out["bots"].([]any)
	if len(bots) != 1 {
		t.Fatalf("expected 1 bot, got %v", out["bots"])
	}
}

func TestStartBudgetExceeded(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{
		"symbol": "ETHUSDT", "strategy": "test",
		"budgetQuote": 5000.0, "startPrice": 2000.0,
	}
	resp, _ := doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for over-budget, got %d", resp.StatusCode)
	}
}

func TestStopBot(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0, "startPrice": 2000.0}
	_, out := doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("no id: %v", out)
	}

	resp, _ := doJSON(t, http.MethodDelete, ts.URL+"/bots/"+id, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", resp.StatusCode)
	}
	_, out = doJSON(t, http.MethodGet, ts.URL+"/bots", nil)
	bots, _ := out["bots"].([]any)
	if len(bots) != 0 {
		t.Fatalf("expected 0 bots after stop")
	}
}

func TestStopUnknownBot(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	resp, _ := doJSON(t, http.MethodDelete, ts.URL+"/bots/nope", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestEmergencyStop(t *testing.T) {
	ts, mgr := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0, "startPrice": 2000.0}
	_, _ = doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	_, _ = doJSON(t, http.MethodPost, ts.URL+"/bots", req)

	resp, _ := doJSON(t, http.MethodPost, ts.URL+"/emergency-stop", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("emergency stop status = %d", resp.StatusCode)
	}
	if len(mgr.List()) != 0 {
		t.Error("all bots should be stopped")
	}
}

func TestBudget(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 300.0, "budgetBase": 2.0, "startPrice": 2000.0}
	_, _ = doJSON(t, http.MethodPost, ts.URL+"/bots", req)

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/budget", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("budget status = %d", resp.StatusCode)
	}
	if out["reservedQuote"].(float64) != 300 {
		t.Errorf("reservedQuote = %v, want 300", out["reservedQuote"])
	}
	if out["availableQuote"].(float64) != 700 {
		t.Errorf("availableQuote = %v, want 700", out["availableQuote"])
	}
}

func TestKillSwitchAPI(t *testing.T) {
	ts, mgr := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0, "startPrice": 2000.0}

	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/bots", req); resp.StatusCode != http.StatusCreated {
		t.Fatalf("start status = %d", resp.StatusCode)
	}

	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/emergency-stop", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("emergency status = %d", resp.StatusCode)
	}
	if !mgr.Halted() {
		t.Fatal("emergency stop should halt trading")
	}

	// New starts are blocked while halted.
	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/bots", req); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("start while halted should be 400, got %d", resp.StatusCode)
	}

	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/resume", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("resume status = %d", resp.StatusCode)
	}
	if mgr.Halted() {
		t.Fatal("resume should disengage halt")
	}
	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/bots", req); resp.StatusCode != http.StatusCreated {
		t.Fatalf("start after resume should succeed, got %d", resp.StatusCode)
	}
}

func TestMarketAndBacktest(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	srv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	srv.SetKlines(func(context.Context, string, string, int) ([]exchange.Kline, error) {
		return []exchange.Kline{
			{High: 110, Low: 90, Close: 100, Volume: 1},
			{High: 112, Low: 98, Close: 105, Volume: 1},
			{High: 115, Low: 100, Close: 110, Volume: 1},
		}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/symbols", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("symbols status = %d", resp.StatusCode)
	}
	if syms, _ := out["symbols"].([]any); len(syms) != 2 {
		t.Fatalf("expected 2 symbols, got %v", out["symbols"])
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/market/stats?symbol=ETHUSDT", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats status = %d body=%v", resp.StatusCode, out)
	}
	if out["bars"].(float64) != 3 {
		t.Fatalf("bars = %v, want 3", out["bars"])
	}
	if out["lastPrice"].(float64) != 110 {
		t.Fatalf("lastPrice = %v, want 110", out["lastPrice"])
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/klines?symbol=ETHUSDT&limit=2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("klines status = %d", resp.StatusCode)
	}
	if ks, _ := out["klines"].([]any); len(ks) != 3 { // mock ignores limit; returns 3
		t.Fatalf("klines len = %d", len(ks))
	}

	resp, out = doJSON(t, http.MethodPost, ts.URL+"/backtest", map[string]any{
		"symbol": "ETHUSDT", "priceRange": 40.0, "gridSize": 4.0, "tradeAmount": 0.01,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("backtest status = %d body=%v", resp.StatusCode, out)
	}
	if _, ok := out["RoundTrips"]; !ok {
		t.Fatalf("backtest result missing RoundTrips: %v", out)
	}
}

func TestMarketStatsNoSource(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	resp, _ := doJSON(t, http.MethodGet, ts.URL+"/market/stats?symbol=ETHUSDT", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 without klines source, got %d", resp.StatusCode)
	}
}

func TestPortfolioAndPnl(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 400.0, "budgetBase": 2.0, "startPrice": 2000.0}
	if resp, _ := doJSON(t, http.MethodPost, ts.URL+"/bots", req); resp.StatusCode != http.StatusCreated {
		t.Fatalf("start status = %d", resp.StatusCode)
	}
	resp, out := doJSON(t, http.MethodGet, ts.URL+"/portfolio", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("portfolio status = %d", resp.StatusCode)
	}
	if out["bots"].(float64) != 1 {
		t.Fatalf("portfolio bots = %v", out["bots"])
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/pnl", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pnl status = %d", resp.StatusCode)
	}
	if _, ok := out["realized"]; !ok {
		t.Fatalf("pnl missing realized: %v", out)
	}
}

func TestSettingsRisk(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	resp, out := doJSON(t, http.MethodPut, ts.URL+"/settings/risk", map[string]any{
		"maxBots": 5, "maxPerBotBudget": 250, "globalMaxDrawdownPct": 20,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put risk status = %d", resp.StatusCode)
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/settings/risk", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get risk status = %d", resp.StatusCode)
	}
	if out["maxBots"].(float64) != 5 || out["maxPerBotBudget"].(float64) != 250 {
		t.Fatalf("unexpected limits: %v", out)
	}
}

func TestUpdateBot(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	req := map[string]any{"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0, "startPrice": 2000.0}
	_, out := doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	id, _ := out["id"].(string)
	resp, _ := doJSON(t, http.MethodPatch, ts.URL+"/bots/"+id, map[string]any{
		"params": map[string]any{"priceRange": 50.0}, "startPrice": 2000.0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d", resp.StatusCode)
	}
	_, out = doJSON(t, http.MethodGet, ts.URL+"/bots", nil)
	bots, _ := out["bots"].([]any)
	if len(bots) != 1 {
		t.Fatalf("bot should still exist after update, got %d", len(bots))
	}
}

func TestBotEquityEndpoint(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	srv.SetEquity(func(botID string, limit int) (any, error) {
		return []map[string]any{{"botID": botID, "netWorth": 123.0}}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/bots/bot-1/equity", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	eq, _ := out["equity"].([]any)
	if len(eq) != 1 {
		t.Fatalf("equity len = %d", len(eq))
	}
}

func TestSettingsPersistHook(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	var saved *manager.RiskLimits
	srv.SetSettingsSaver(func(l manager.RiskLimits) error { saved = &l; return nil })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, _ := doJSON(t, http.MethodPut, ts.URL+"/settings/risk", map[string]any{"maxBots": 4})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if saved == nil || saved.MaxBots != 4 {
		t.Fatalf("settings saver not called correctly: %+v", saved)
	}
}

func TestMountUnderAPIPrefix(t *testing.T) {
	ts, _ := testServer(t, 1000, 10)
	// testServer mounts at root; build a prefixed handler too.
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	_ = ts
	root := http.NewServeMux()
	srv := New(mgr, nil)
	srv.Mount(root, "/api")
	hts := httptest.NewServer(root)
	t.Cleanup(hts.Close)

	resp, _ := doJSON(t, http.MethodGet, hts.URL+"/api/health", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health status = %d", resp.StatusCode)
	}
}

func TestReconcileEndpoint(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	srv.SetReconcile(func(context.Context) (Reconcile, error) {
		return Reconcile{QuoteExpected: 100, QuoteActual: 101, BaseExpected: 1, BaseActual: 1}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/reconcile", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if out["quoteExpected"].(float64) != 100 || out["quoteActual"].(float64) != 101 {
		t.Fatalf("unexpected reconcile: %v", out)
	}
}
