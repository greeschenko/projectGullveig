package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/strategy"
)

// TestIntegration_StartGridBotPlacesOrders wires the full stack:
// HTTP API -> BotManager -> core.Bot -> grid strategy -> exchange broker -> mock exchange.
func TestIntegration_StartGridBotPlacesOrders(t *testing.T) {
	mock := exchange.NewMockClient() // ETH 0.5, USDT 1000
	mock.SetTicker("ETHUSDT", 2000)

	strategies := exec.Strategies()
	mgr := manager.New(1000, 0.5,
		func(symbol string) strategy.Broker { return exec.NewExchangeBroker(mock, symbol) },
		func(symbol string) core.MarketFunc { return exec.TickerMarket(mock, symbol) },
		func(name string, broker strategy.Broker) (strategy.Strategy, error) {
			return strategies[name](broker), nil
		},
	)

	srv := New(mgr, exec.SymbolPrice(mock))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	req := map[string]any{
		"symbol":          "ETHUSDT",
		"strategy":        "grid",
		"budgetQuote":     500.0,
		"budgetBase":      0.1,
		"intervalSeconds": 3600.0,
		"startPrice":      2000.0,
		"params": map[string]any{
			"priceRange":  200.0,
			"gridSize":    4.0,
			"tradeAmount": 0.01,
		},
	}
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/bots", req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start failed: status=%d body=%v", resp.StatusCode, out)
	}

	open, err := mock.ListOpenOrders(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	// gridSize 4 -> 5 levels -> 5 orders
	if len(open) != 5 {
		t.Fatalf("expected 5 grid orders placed on exchange, got %d", len(open))
	}

	// Simulate a fill of one order and run a sync pass: a counter order must
	// be placed, keeping the number of open orders at 5.
	filled := open[0]
	mock.FillOrder(filled.ID)
	mgr.SyncOnce(context.Background())

	openAfter, _ := mock.ListOpenOrders(context.Background(), "ETHUSDT")
	if len(openAfter) != 5 {
		t.Fatalf("expected 5 open orders after fill+counter, got %d", len(openAfter))
	}
	hasCounter := false
	for _, o := range openAfter {
		if o.Price == filled.Price && o.Side != filled.Side {
			hasCounter = true
		}
	}
	if !hasCounter {
		t.Errorf("expected a counter order at price %v opposite to %s", filled.Price, filled.Side)
	}
}
