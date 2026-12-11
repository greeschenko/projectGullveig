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
