package pairs

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/futures"
)

type staticKlineSource struct {
	ks map[string][]exchange.Kline
}

func (s *staticKlineSource) Klines(_ context.Context, sym, _ string, _ int) ([]exchange.Kline, error) {
	return s.ks[sym], nil
}
func (s *staticKlineSource) PlaceMarket(context.Context, string, exchange.OrderSide, float64, bool) (string, error) {
	return "", nil
}
func (s *staticKlineSource) Position(context.Context, string) (float64, error) { return 0, nil }

func klinesFrom(prices []float64, lastMult float64, t0 time.Time) []exchange.Kline {
	out := make([]exchange.Kline, len(prices))
	for i, p := range prices {
		if i == len(prices)-1 {
			p *= lastMult
		}
		out[i] = exchange.Kline{
			OpenTime: t0.Add(time.Duration(i) * time.Hour),
			Open:     p, High: p, Low: p, Close: p,
		}
	}
	return out
}

func TestRunnerWithPaperBrokerEntryExit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "paper.json")
	baseA, baseB := cointegrated(120, 9)
	t0 := time.Unix(1700000000, 0)

	src := &staticKlineSource{ks: map[string][]exchange.Kline{}}
	src.ks["AAA"] = klinesFrom(baseA, 1.5, t0) // force |z| >= EntryZ
	src.ks["BBB"] = klinesFrom(baseB, 1.0, t0)

	pb, err := futures.NewPaperBroker(src, 1000, 0.0004, path)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(pb, LiveConfig{
		SymbolA: "AAA", SymbolB: "BBB", Interval: "1h",
		Params:    Params{Lookback: 100, EntryZ: 2, ExitZ: 100, StopZ: 1000},
		NotionalA: 500,
	})

	if err := r.Step(ctx); err != nil {
		t.Fatalf("step 1: %v", err)
	}
	if r.State().Pos != -1 {
		t.Fatalf("expected short-spread pos -1, got %d (z=%.2f)", r.State().Pos, r.State().Z)
	}
	s := pb.Snapshot()
	if s.Orders != 2 || s.Fees <= 0 {
		t.Fatalf("expected 2 orders and fees>0, got orders=%d fees=%v", s.Orders, s.Fees)
	}
	qA, _ := pb.Position(ctx, "AAA")
	qB, _ := pb.Position(ctx, "BBB")
	if qA >= 0 || qB <= 0 {
		t.Fatalf("expected short A / long B, got qA=%v qB=%v", qA, qB)
	}

	// Revert spread -> exit (ExitZ huge forces close).
	src.ks["AAA"] = klinesFrom(baseA, 1.0, t0)
	if err := r.Step(ctx); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	if r.State().Pos != 0 {
		t.Fatalf("expected flat after exit, got %d", r.State().Pos)
	}
	s = pb.Snapshot()
	if s.Orders != 4 || s.Trades != 2 { // two leg-closes per spread round trip
		t.Fatalf("orders=%d trades=%d, want 4 / 2", s.Orders, s.Trades)
	}

	// Persistence across a fresh PaperBroker.
	pb2, err := futures.NewPaperBroker(src, 1000, 0.0004, path)
	if err != nil {
		t.Fatal(err)
	}
	s2 := pb2.Snapshot()
	if math.Abs(s2.Realized-s.Realized) > 1e-9 || s2.Orders != 4 {
		t.Fatalf("persistence mismatch: %+v vs %+v", s2, s)
	}
}
