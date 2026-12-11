package exec

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestExchangeBrokerPlaceAndCancel(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")

	id, err := b.PlaceLimit(context.Background(), exchange.OrderSideBuy, 1900, 0.01)
	if err != nil {
		t.Fatalf("PlaceLimit failed: %v", err)
	}
	if id == "" {
		t.Fatal("expected order id")
	}

	open, _ := mock.ListOpenOrders(context.Background(), "ETHUSDT")
	if len(open) != 1 {
		t.Fatalf("expected 1 open order, got %d", len(open))
	}

	if err := b.Cancel(context.Background(), id); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	open, _ = mock.ListOpenOrders(context.Background(), "ETHUSDT")
	if len(open) != 0 {
		t.Fatalf("expected 0 open orders after cancel, got %d", len(open))
	}
}

func TestExchangeBrokerFilters(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")
	f := b.Filters()
	if f.TickSize <= 0 || f.StepSize <= 0 {
		t.Fatalf("expected positive filters, got %+v", f)
	}
	// second call uses cache and must be identical
	if b.Filters() != f {
		t.Fatal("filters should be cached")
	}
}

func TestTickerMarket(t *testing.T) {
	mock := exchange.NewMockClient()
	mock.SetTicker("ETHUSDT", 2222)
	mf := TickerMarket(mock, "ETHUSDT")
	m, err := mf(context.Background())
	if err != nil {
		t.Fatalf("market func failed: %v", err)
	}
	if m.Price != 2222 {
		t.Fatalf("price = %v, want 2222", m.Price)
	}
}

func TestStrategiesRegistry(t *testing.T) {
	if _, ok := Strategies()["grid"]; !ok {
		t.Fatal("expected grid strategy registered")
	}
}
