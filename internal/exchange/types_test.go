package exchange

import (
	"context"
	"testing"
	"time"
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

func TestCreateCounterOrder(t *testing.T) {
	o := Order{
		ID:        "1",
		Symbol:    "ETHUSDT",
		Price:     2000,
		Quantity:  0.1,
		Side:      OrderSideBuy,
		Type:      OrderTypeLimit,
		Status:    OrderStatusFilled,
		CreatedAt: time.Now(),
	}
	counter := o.CreateCounterOrder()
	if counter.Side != OrderSideSell {
		t.Errorf("Counter side = %v, want SELL", counter.Side)
	}
	if counter.Price != o.Price {
		t.Errorf("Counter price = %v, want %v", counter.Price, o.Price)
	}
	if counter.Quantity != o.Quantity {
		t.Errorf("Counter quantity = %v, want %v", counter.Quantity, o.Quantity)
	}
	if counter.Symbol != o.Symbol {
		t.Errorf("Counter symbol = %v, want %v", counter.Symbol, o.Symbol)
	}
	if counter.Type != OrderTypeLimit {
		t.Errorf("Counter type = %v, want LIMIT", counter.Type)
	}
}

func TestCreateCounterOrderBuyToSell(t *testing.T) {
	o := Order{Side: OrderSideBuy}
	counter := o.CreateCounterOrder()
	if counter.Side != OrderSideSell {
		t.Error("Buy order should create Sell counter-order")
	}
}

func TestCreateCounterOrderSellToBuy(t *testing.T) {
	o := Order{Side: OrderSideSell}
	counter := o.CreateCounterOrder()
	if counter.Side != OrderSideBuy {
		t.Error("Sell order should create Buy counter-order")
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
