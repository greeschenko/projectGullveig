package futures

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

type fakeKlineSource struct {
	ks map[string][]exchange.Kline
}

func (f *fakeKlineSource) Klines(_ context.Context, symbol, _ string, _ int) ([]exchange.Kline, error) {
	return f.ks[symbol], nil
}
func (f *fakeKlineSource) PlaceMarket(context.Context, string, exchange.OrderSide, float64, bool) (string, error) {
	return "", nil
}
func (f *fakeKlineSource) Position(context.Context, string) (float64, error) { return 0, nil }

func setPrice(f *fakeKlineSource, sym string, p float64) {
	f.ks[sym] = []exchange.Kline{{Close: p}}
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestPaperBrokerLongRoundTrip(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "paper.json")
	src := &fakeKlineSource{ks: map[string][]exchange.Kline{}}
	setPrice(src, "AAA", 100)
	pb, err := NewPaperBroker(src, 1000, 0.001, path)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = pb.Klines(ctx, "AAA", "1h", 1) // sets price 100
	if _, err := pb.PlaceMarket(ctx, "AAA", exchange.OrderSideBuy, 1, false); err != nil {
		t.Fatal(err)
	}
	if q, _ := pb.Position(ctx, "AAA"); q != 1 {
		t.Fatalf("position = %v, want 1", q)
	}
	s := pb.Snapshot()
	if !approx(s.Fees, 0.1) || !approx(s.Equity, 999.9) {
		t.Fatalf("after buy: fees=%v equity=%v", s.Fees, s.Equity)
	}

	setPrice(src, "AAA", 110)
	_, _ = pb.Klines(ctx, "AAA", "1h", 1)
	s = pb.Snapshot()
	if !approx(s.Unrealized, 10) || !approx(s.Equity, 1009.9) {
		t.Fatalf("after price up: unreal=%v equity=%v", s.Unrealized, s.Equity)
	}

	if _, err := pb.PlaceMarket(ctx, "AAA", exchange.OrderSideSell, 1, true); err != nil {
		t.Fatal(err)
	}
	s = pb.Snapshot()
	if !approx(s.Realized, 10) || s.Trades != 1 || s.Wins != 1 {
		t.Fatalf("after close: realized=%v trades=%d wins=%d", s.Realized, s.Trades, s.Wins)
	}
	if q, _ := pb.Position(ctx, "AAA"); q != 0 {
		t.Fatalf("position = %v, want 0", q)
	}
	// fee total = 0.1 + 0.11 = 0.21 ; equity = 1000 + 10 - 0.21
	if !approx(s.Fees, 0.21) || !approx(s.Equity, 1009.79) {
		t.Fatalf("final fees=%v equity=%v", s.Fees, s.Equity)
	}

	// reload persists state
	pb2, err := NewPaperBroker(src, 1000, 0.001, path)
	if err != nil {
		t.Fatal(err)
	}
	s2 := pb2.Snapshot()
	if !approx(s2.Realized, 10) || s2.Trades != 1 {
		t.Fatalf("reloaded state wrong: %+v", s2)
	}
}

func TestPaperBrokerShortAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "paper.json")
	src := &fakeKlineSource{ks: map[string][]exchange.Kline{}}
	setPrice(src, "AAA", 100)
	pb, _ := NewPaperBroker(src, 1000, 0.0, path)
	_, _ = pb.Klines(ctx, "AAA", "1h", 1)
	if _, err := pb.PlaceMarket(ctx, "AAA", exchange.OrderSideSell, 1, false); err != nil {
		t.Fatal(err)
	}
	setPrice(src, "AAA", 90)
	_, _ = pb.Klines(ctx, "AAA", "1h", 1)
	if s := pb.Snapshot(); !approx(s.Unrealized, 10) {
		t.Fatalf("short unrealized = %v, want 10", s.Unrealized)
	}

	// open position persists across restarts
	pb2, _ := NewPaperBroker(src, 1000, 0.0, path)
	if q, _ := pb2.Position(ctx, "AAA"); q != -1 {
		t.Fatalf("reloaded position = %v, want -1", q)
	}
}
