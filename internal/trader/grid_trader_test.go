package trader

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/order"
)

func newTestTrader(t *testing.T, mock *exchange.MockClient) (*GridTrader, *order.Store) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Trading.Pair = "ETHUSDT"
	cfg.Trading.PriceRange = 200
	cfg.Trading.GridSize = 4
	cfg.Trading.TradeAmount = 0.01

	log := logger.NewLogger("", "")
	store := order.NewStore()
	mgr := order.NewManagerWithStore(mock, log, store)
	return NewGridTrader(mock, log, cfg, mgr), store
}

func TestGridTraderStartPlacesGrid(t *testing.T) {
	mock := exchange.NewMockClient()
	gt, store := newTestTrader(t, mock)

	if err := gt.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// gridSize + 1 = 5 orders
	if got := len(store.List()); got != 5 {
		t.Fatalf("expected 5 orders placed, got %d", got)
	}
}

func TestGridTraderStartReturnsErrorWhenTickerFails(t *testing.T) {
	mock := exchange.NewMockClient()
	mock.SetTickerError(context.Canceled)
	gt, _ := newTestTrader(t, mock)

	if err := gt.Start(context.Background()); err == nil {
		t.Fatal("expected error when ticker fetch fails")
	}
}
