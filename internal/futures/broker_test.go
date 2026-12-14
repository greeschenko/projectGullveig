package futures

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestMockBrokerOrdersAndPosition(t *testing.T) {
	ctx := context.Background()
	m := NewMockBroker()
	m.SetKlines("ETHUSDT", []exchange.Kline{{Close: 100}, {Close: 101}})

	if _, err := m.PlaceMarket(ctx, "ETHUSDT", exchange.OrderSideBuy, 0.5, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := m.Position(ctx, "ETHUSDT"); p != 0.5 {
		t.Fatalf("position = %v, want 0.5", p)
	}
	if _, err := m.PlaceMarket(ctx, "ETHUSDT", exchange.OrderSideSell, 0.5, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := m.Position(ctx, "ETHUSDT"); p != 0 {
		t.Fatalf("position = %v, want 0", p)
	}
	if len(m.Orders()) != 2 {
		t.Fatalf("orders = %d, want 2", len(m.Orders()))
	}
	ks, _ := m.Klines(ctx, "ETHUSDT", "1h", 1)
	if len(ks) != 1 || ks[0].Close != 101 {
		t.Fatalf("unexpected klines: %+v", ks)
	}
	if _, err := m.PlaceMarket(ctx, "ETHUSDT", exchange.OrderSideBuy, 0, false); err == nil {
		t.Fatal("expected error for non-positive qty")
	}
}

func TestNewBinanceBrokerEndpoint(t *testing.T) {
	b := NewBinance("k", "s", "https://testnet.binancefuture.com")
	if b.c.BaseURL != "https://testnet.binancefuture.com" {
		t.Fatalf("base url = %q", b.c.BaseURL)
	}
}
