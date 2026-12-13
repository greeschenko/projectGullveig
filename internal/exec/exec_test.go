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

func TestExchangeBrokerPollEventsFill(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")

	id, err := b.PlaceLimit(context.Background(), exchange.OrderSideBuy, 1900, 0.01)
	if err != nil {
		t.Fatal(err)
	}

	// Not filled yet -> no events.
	events, _ := b.PollEvents(context.Background())
	if len(events) != 0 {
		t.Fatalf("expected no events before fill, got %d", len(events))
	}

	mock.FillOrder(id)
	events, _ = b.PollEvents(context.Background())
	if len(events) != 1 {
		t.Fatalf("expected 1 fill event, got %d", len(events))
	}
	ev := events[0]
	if ev.OrderID != id || ev.Status != exchange.OrderStatusFilled || ev.Side != exchange.OrderSideBuy {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.Price != 1900 || ev.Qty != 0.01 {
		t.Fatalf("unexpected event price/qty: %+v", ev)
	}

	// Fill is reported once.
	events, _ = b.PollEvents(context.Background())
	if len(events) != 0 {
		t.Fatalf("fill should not repeat, got %d", len(events))
	}
}

func TestExchangeBrokerPollEventsCancel(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")

	id, _ := b.PlaceLimit(context.Background(), exchange.OrderSideSell, 2100, 0.01)
	mock.SetOrderStatus(id, exchange.OrderStatusCanceled)

	events, _ := b.PollEvents(context.Background())
	if len(events) != 1 || events[0].Status != exchange.OrderStatusCanceled {
		t.Fatalf("expected cancel event, got %+v", events)
	}
}

func TestExchangeBrokerCancelRemovesTracking(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")
	id, _ := b.PlaceLimit(context.Background(), exchange.OrderSideBuy, 1900, 0.01)
	if err := b.Cancel(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	events, _ := b.PollEvents(context.Background())
	if len(events) != 0 {
		t.Fatalf("cancelled order should not emit events, got %d", len(events))
	}
}

func TestDryRunBroker(t *testing.T) {
	b := NewDryRunBroker()
	if b.Filters().TickSize <= 0 {
		t.Fatal("expected filters")
	}
	id, err := b.PlaceLimit(context.Background(), exchange.OrderSideBuy, 100, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("expected id")
	}
	if err := b.Cancel(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeBrokerFeeOnFill(t *testing.T) {
	mock := exchange.NewMockClient()
	b := NewExchangeBroker(mock, "ETHUSDT")
	b.SetFeeRate(0.001)
	id, _ := b.PlaceLimit(context.Background(), exchange.OrderSideBuy, 100, 1)
	mock.FillOrder(id)
	events, _ := b.PollEvents(context.Background())
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	// fee = 100 * 1 * 0.001 = 0.1
	if events[0].Fee != 0.1 {
		t.Fatalf("fee = %v, want 0.1", events[0].Fee)
	}
}
