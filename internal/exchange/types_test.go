package exchange

import (
	"context"
	"testing"
)

func TestMockGetAccount(t *testing.T) {
	m := NewMockClient()
	acc, err := m.GetAccount(context.Background())
	if err != nil {
		t.Fatalf("GetAccount failed: %v", err)
	}
	if acc["ETH"] == nil || acc["USDT"] == nil {
		t.Fatalf("expected ETH and USDT in account, got %v", acc)
	}
	if acc["USDT"].Free != 1000 {
		t.Fatalf("USDT free = %v, want 1000", acc["USDT"].Free)
	}
}

func TestMockListOpenOrders(t *testing.T) {
	m := NewMockClient()
	ctx := context.Background()

	o1, _ := m.PlaceOrder(ctx, Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: OrderSideBuy, Type: OrderTypeLimit})
	o2, _ := m.PlaceOrder(ctx, Order{Symbol: "ETHUSDT", Price: 2100, Quantity: 0.1, Side: OrderSideSell, Type: OrderTypeLimit})

	m.FillOrder(o1.ID)

	open, err := m.ListOpenOrders(ctx, "ETHUSDT")
	if err != nil {
		t.Fatal("ListOpenOrders failed:", err)
	}

	if len(open) != 1 {
		t.Fatalf("expected 1 open order, got %d", len(open))
	}
	if open[0].ID != o2.ID {
		t.Errorf("expected open order %s, got %s", o2.ID, open[0].ID)
	}
}
