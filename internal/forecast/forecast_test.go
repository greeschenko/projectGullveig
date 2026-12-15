package forecast

import (
	"math"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func mkKlines(closes []float64, spread float64) []exchange.Kline {
	out := make([]exchange.Kline, len(closes))
	t0 := time.Unix(1700000000, 0)
	for i, c := range closes {
		out[i] = exchange.Kline{
			OpenTime: t0.Add(time.Duration(i) * time.Hour),
			Open:     c, High: c + spread, Low: c - spread, Close: c, Volume: 100,
		}
	}
	return out
}

func flatSeries(n int, price float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = price + 2*math.Sin(float64(i)*1.7) + 1.3*math.Cos(float64(i)*0.9)
	}
	return out
}

func TestAnalyzeRangeIsGridViable(t *testing.T) {
	// Oscillating around a level with enough ATR to cover 0.1% fees.
	ks := mkKlines(flatSeries(200, 1000), 6)
	f := Analyze("ETHUSDT", "1h", ks, Params{FeeRate: 0.001, GridSize: 20})
	if f.Regime != RegimeRange {
		t.Fatalf("regime = %q, want range (trendZ=%.2f volPct=%.2f)", f.Regime, f.TrendZ, f.VolPercentile)
	}
	if !f.GridViable {
		t.Fatalf("expected grid viable: %+v", f)
	}
	if f.SuggestedStep <= f.BreakEvenStep {
		t.Fatalf("step %v should exceed break-even %v", f.SuggestedStep, f.BreakEvenStep)
	}
	if want := f.SuggestedStep * 20; math.Abs(f.SuggestedPriceRange-want) > 1e-6 {
		t.Fatalf("priceRange = %v, want step*20 = %v", f.SuggestedPriceRange, want)
	}
	if f.Direction != DirectionFlat {
		t.Fatalf("direction = %q, want flat", f.Direction)
	}
	if f.Reason == "" {
		t.Fatal("reason should be set")
	}
}

func TestAnalyzeStrongTrendPausesGrid(t *testing.T) {
	// Steady uptrend of 0.5% per bar for 200 bars.
	prices := make([]float64, 200)
	p := 1000.0
	for i := range prices {
		prices[i] = p
		p *= 1.005
	}
	f := Analyze("ETHUSDT", "1h", mkKlines(prices, 1), Params{FeeRate: 0.001})
	if f.Regime != RegimeTrendUp {
		t.Fatalf("regime = %q, want trend_up (trendZ=%.2f)", f.Regime, f.TrendZ)
	}
	if f.GridViable {
		t.Fatalf("grid should be paused in strong trend: %+v", f)
	}
	if f.Direction != DirectionUp || f.DirectionScore <= 0 {
		t.Fatalf("direction = %q score=%v, want up/positive", f.Direction, f.DirectionScore)
	}
}

func TestAnalyzeStrongDowntrend(t *testing.T) {
	prices := make([]float64, 200)
	p := 1000.0
	for i := range prices {
		prices[i] = p
		p *= 0.995
	}
	f := Analyze("ETHUSDT", "1h", mkKlines(prices, 1), Params{FeeRate: 0.001})
	if f.Regime != RegimeTrendDown {
		t.Fatalf("regime = %q, want trend_down (trendZ=%.2f)", f.Regime, f.TrendZ)
	}
	if f.GridViable {
		t.Fatal("grid should be paused in downtrend")
	}
	if f.Direction != DirectionDown {
		t.Fatalf("direction = %q, want down", f.Direction)
	}
}

func TestAnalyzeLowATRNotViable(t *testing.T) {
	// Almost flat: ATR ~0.02, far below break-even ~2.0 for price 1000.
	ks := mkKlines(flatSeries(200, 1000), 0.01)
	f := Analyze("ETHUSDT", "1h", ks, Params{FeeRate: 0.001})
	if f.GridViable {
		t.Fatalf("tiny ATR should not be viable: atr=%v be=%v", f.ATR, f.BreakEvenStep)
	}
}

func TestAnalyzeInsufficientHistory(t *testing.T) {
	f := Analyze("ETHUSDT", "1h", mkKlines([]float64{100, 101, 102}, 1), Params{})
	if f.Regime != RegimeUnknown || f.GridViable {
		t.Fatalf("short history should be unknown/not viable: %+v", f)
	}
	if f.Reason == "" {
		t.Fatal("expected reason")
	}
}

func TestSeriesIsCausal(t *testing.T) {
	base := flatSeries(120, 1000)
	ks := mkKlines(base, 5)
	series := Series("ETHUSDT", "1h", ks, Params{})
	// Forecast at index i must match Analyze on the prefix ending at i exactly.
	// This proves future candles in the series do not influence earlier points.
	for _, i := range []int{25, 60, 90, 119} {
		prefix := Analyze("ETHUSDT", "1h", ks[:i+1], Params{})
		if series[i] != prefix {
			t.Fatalf("series[%d] differs from prefix Analyze:\n got %+v\nwant %+v", i, series[i], prefix)
		}
	}
}
