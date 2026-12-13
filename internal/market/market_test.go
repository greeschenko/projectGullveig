package market

import (
	"math"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func almost(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestVolatilityFlat(t *testing.T) {
	if v := Volatility([]float64{100, 100, 100, 100}); v != 0 {
		t.Fatalf("flat volatility = %v, want 0", v)
	}
}

func TestVolatilityPositive(t *testing.T) {
	if v := Volatility([]float64{100, 110, 100, 110}); v <= 0 {
		t.Fatalf("expected positive volatility, got %v", v)
	}
}

func TestVolatilityShort(t *testing.T) {
	if v := Volatility([]float64{100}); v != 0 {
		t.Fatalf("single price volatility = %v, want 0", v)
	}
}

func TestTrendPct(t *testing.T) {
	if v := TrendPct([]float64{100, 105, 110}); !almost(v, 10) {
		t.Fatalf("uptrend = %v, want 10", v)
	}
	if v := TrendPct([]float64{110, 105, 100}); !almost(v, (100.0-110.0)/110.0*100) {
		t.Fatalf("downtrend = %v", v)
	}
	if v := TrendPct([]float64{100}); v != 0 {
		t.Fatalf("single trend = %v, want 0", v)
	}
}

func TestRangePct(t *testing.T) {
	ks := []exchange.Kline{
		{High: 110, Low: 90},
		{High: 120, Low: 100},
		{High: 105, Low: 95, Close: 100},
	}
	// (maxHigh 120 - minLow 90) / lastClose 100 * 100 = 30
	if v := RangePct(ks); !almost(v, 30) {
		t.Fatalf("rangePct = %v, want 30", v)
	}
}

func TestATR(t *testing.T) {
	ks := []exchange.Kline{
		{High: 11, Low: 9, Close: 10},
		{High: 12, Low: 8, Close: 11},  // prevClose 10 -> TR 4
		{High: 13, Low: 11, Close: 12}, // prevClose 11 -> TR 2
	}
	// ATR(period=2) = (4+2)/2 = 3
	if v := ATR(ks, 2); !almost(v, 3) {
		t.Fatalf("atr = %v, want 3", v)
	}
	if v := ATR(ks[:1], 2); v != 0 {
		t.Fatalf("atr of single kline = %v, want 0", v)
	}
}

func TestSummarize(t *testing.T) {
	now := time.Unix(0, 0)
	ks := []exchange.Kline{
		{OpenTime: now, Open: 100, High: 105, Low: 95, Close: 100, Volume: 10},
		{OpenTime: now.Add(time.Hour), Open: 100, High: 110, Low: 100, Close: 108, Volume: 20},
		{OpenTime: now.Add(2 * time.Hour), Open: 108, High: 112, Low: 104, Close: 110, Volume: 30},
	}
	s := Summarize("ETHUSDT", ks)
	if s.Symbol != "ETHUSDT" {
		t.Errorf("symbol = %q", s.Symbol)
	}
	if !almost(s.LastPrice, 110) {
		t.Errorf("last = %v, want 110", s.LastPrice)
	}
	if s.Bars != 3 {
		t.Errorf("bars = %d", s.Bars)
	}
	if !almost(s.Volume, 60) {
		t.Errorf("volume = %v, want 60", s.Volume)
	}
	if s.Volatility <= 0 {
		t.Errorf("volatility should be positive")
	}
	// range = (112-95)/110*100
	wantRange := (112.0 - 95.0) / 110.0 * 100
	if !almost(s.RangePct, wantRange) {
		t.Errorf("rangePct = %v, want %v", s.RangePct, wantRange)
	}
}

func TestSummarizeEmpty(t *testing.T) {
	s := Summarize("X", nil)
	if s.Bars != 0 || s.LastPrice != 0 {
		t.Fatalf("empty summarize = %+v", s)
	}
}

func TestSpreadPct(t *testing.T) {
	// bid 100, ask 101 -> spread 1/100.5*100
	if v := SpreadPct(100, 101); !almost(v, 1.0/100.5*100) {
		t.Fatalf("spread = %v", v)
	}
	if v := SpreadPct(0, 0); v != 0 {
		t.Fatalf("zero spread = %v", v)
	}
}

func TestBreakEvenStep(t *testing.T) {
	if v := BreakEvenStep(1470, 0.001); !almost(v, 2.94) {
		t.Fatalf("break-even = %v, want 2.94", v)
	}
	if BreakEvenStep(0, 0.001) != 0 || BreakEvenStep(100, 0) != 0 {
		t.Fatal("break-even should be 0 for zero inputs")
	}
}

func TestSuggestStep(t *testing.T) {
	// atr large enough: 1.5 * break-even
	if v := SuggestStep(1470, 14, 0.001); !almost(v, 4.41) {
		t.Fatalf("suggest (big atr) = %v, want 4.41", v)
	}
	// atr small (< break-even): fall back to break-even*1.05
	if v := SuggestStep(1470, 1, 0.001); !almost(v, 2.94*1.05) {
		t.Fatalf("suggest (tiny atr) = %v", v)
	}
	// atr between: capped to atr (still above break-even)
	if v := SuggestStep(1470, 4, 0.001); !almost(v, 4) {
		t.Fatalf("suggest (mid atr) = %v, want 4", v)
	}
	pr, step := SuggestGrid(1470, 14, 0.001, 20)
	if !almost(step, 4.41) || !almost(pr, 4.41*20) {
		t.Fatalf("suggest grid = %v/%v", pr, step)
	}
}
