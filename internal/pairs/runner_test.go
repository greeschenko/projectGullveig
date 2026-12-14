package pairs

import (
	"context"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/futures"
)

func toKlines(prices []float64, start time.Time) []exchange.Kline {
	out := make([]exchange.Kline, len(prices))
	for i, p := range prices {
		out[i] = exchange.Kline{
			OpenTime: start.Add(time.Duration(i) * time.Hour),
			Open:     p, High: p, Low: p, Close: p,
		}
	}
	return out
}

func TestRunnerEntryExit(t *testing.T) {
	ctx := context.Background()
	br := futures.NewMockBroker()
	baseA, baseB := cointegrated(51, 5)
	spikedA := append([]float64(nil), baseA...)
	spikedA[len(spikedA)-1] *= 1.2 // force |z| >= EntryZ
	t0 := time.Unix(1700000000, 0)

	br.SetKlines("AAA", toKlines(spikedA, t0))
	br.SetKlines("BBB", toKlines(baseB, t0))

	r := NewRunner(br, LiveConfig{
		SymbolA: "AAA", SymbolB: "BBB", Interval: "1h",
		Params:    Params{Lookback: 50, EntryZ: 2, ExitZ: 100, StopZ: 1000},
		NotionalA: 1000,
	})

	if err := r.Step(ctx); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	st := r.State()
	if st.Pos != -1 {
		t.Fatalf("expected short-spread pos -1, got %d (z=%.2f)", st.Pos, st.Z)
	}
	orders := br.Orders()
	if len(orders) != 2 {
		t.Fatalf("expected 2 open orders, got %d", len(orders))
	}
	if orders[0].Symbol != "AAA" || orders[0].Side != exchange.OrderSideSell {
		t.Errorf("leg A should be SELL, got %+v", orders[0])
	}
	if orders[1].Symbol != "BBB" || orders[1].Side != exchange.OrderSideBuy {
		t.Errorf("leg B should be BUY, got %+v", orders[1])
	}

	// Revert to normal spread -> ExitZ=100 forces exit on next step.
	br.SetKlines("AAA", toKlines(baseA, t0))
	if err := r.Step(ctx); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if r.State().Pos != 0 {
		t.Fatalf("expected flat after exit, got %d", r.State().Pos)
	}
	orders = br.Orders()
	if len(orders) != 4 {
		t.Fatalf("expected 4 total orders after exit, got %d", len(orders))
	}
	if orders[2].Side != exchange.OrderSideBuy || !orders[2].ReduceOnly {
		t.Errorf("close leg A should be reduce-only BUY, got %+v", orders[2])
	}
	if orders[3].Side != exchange.OrderSideSell || !orders[3].ReduceOnly {
		t.Errorf("close leg B should be reduce-only SELL, got %+v", orders[3])
	}
	if r.State().Trades != 1 {
		t.Errorf("trades = %d, want 1", r.State().Trades)
	}
}
