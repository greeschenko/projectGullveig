package exchange

import (
	"testing"
	"time"
)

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
