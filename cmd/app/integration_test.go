package main

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/order"
	"greeschenko/projectGullveig/internal/trader"
)

// TestIntegration_GridPlaceAndCounterOnFill wires the real components together
// (trader + order manager + mock exchange) and verifies the core loop:
// place grid -> fill one order -> sync places a counter order in its place.
func TestIntegration_GridPlaceAndCounterOnFill(t *testing.T) {
	mock := exchange.NewMockClient()
	mock.SetTicker("ETHUSDT", 2000)
	log := logger.NewLogger("", "")

	cfg := &config.Config{}
	cfg.Trading.Pair = "ETHUSDT"
	cfg.Trading.PriceRange = 200
	cfg.Trading.GridSize = 4
	cfg.Trading.TradeAmount = 0.01

	store := order.NewStore()
	mgr := order.NewManagerWithStore(mock, log, store)
	gt := trader.NewGridTrader(mock, log, cfg, mgr)

	ctx := context.Background()
	if err := gt.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	initial := len(store.List())
	if initial != 5 { // gridSize + 1
		t.Fatalf("expected 5 orders after start, got %d", initial)
	}

	orders := store.List()
	filled := orders[0]
	mock.FillOrder(filled.ID)

	if err := mgr.SyncOrderStatuses(ctx); err != nil {
		t.Fatalf("SyncOrderStatuses failed: %v", err)
	}

	after := store.List()
	if len(after) != initial {
		t.Fatalf("expected %d orders after counter (fill replaced), got %d", initial, len(after))
	}
	if _, ok := store.Get(filled.ID); ok {
		t.Error("filled order should be removed from the store")
	}

	hasCounter := false
	for _, o := range after {
		if o.Side != filled.Side {
			hasCounter = true
			break
		}
	}
	if !hasCounter {
		t.Error("expected a counter order of the opposite side")
	}
}
