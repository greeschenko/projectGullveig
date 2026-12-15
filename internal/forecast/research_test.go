package forecast

import "testing"

func TestEvaluateGridFilterCausalAndDeterministic(t *testing.T) {
	// Oscillating series: some windows run; results must be deterministic.
	closes := flatSeries(1200, 1000)
	ks := mkKlines(closes, 6)
	cfg := GridResearchConfig{Window: 200, Context: 200, GridSize: 20, MaxAmount: 0.01, BudgetQuote: 1000, BudgetBase: 0.5, FeeRate: 0.001}
	r1 := EvaluateGridFilter(ks, cfg)
	r2 := EvaluateGridFilter(ks, cfg)
	if r1 != r2 {
		t.Fatal("EvaluateGridFilter is not deterministic")
	}
	if r1.Always.Windows == 0 || r1.Always.Windows != r1.Filtered.Windows {
		t.Fatalf("unexpected windows: %+v", r1)
	}
	if r1.Always.Traded+r1.Always.Skips != r1.Always.Windows {
		t.Fatalf("always traded+skips mismatch: %+v", r1.Always)
	}
	if r1.Filtered.Traded+r1.Filtered.Skips != r1.Filtered.Windows {
		t.Fatalf("filtered traded+skips mismatch: %+v", r1.Filtered)
	}
	if r1.Always.Traded == 0 {
		t.Fatalf("expected at least one traded window, got %+v", r1.Always)
	}
	if r1.Filtered.Traded > r1.Always.Traded {
		t.Fatalf("filtered should never trade more windows than always: %+v vs %+v", r1.Filtered, r1.Always)
	}
}

func TestEvaluateGridFilterSkipsDowntrend(t *testing.T) {
	// Strong steady downtrend in every context -> trend_down -> filter skips.
	prices := make([]float64, 1000)
	p := 50000.0
	for i := range prices {
		prices[i] = p
		p *= 0.995
	}
	ks := mkKlines(prices, 5)
	r := EvaluateGridFilter(ks, GridResearchConfig{Window: 200, Context: 200})
	if r.Filtered.Traded != 0 {
		t.Fatalf("expected filtered to skip all trend windows, got %+v", r.Filtered)
	}
	if r.Always.Traded == 0 {
		t.Fatalf("expected always to trade some windows, got %+v", r.Always)
	}
}

func TestEvaluateDirectionWalkForward(t *testing.T) {
	// Persistent uptrend with wiggle: walk-forward should complete folds.
	closes := flatSeries(3200, 1000)
	drift := 1.0
	for i := range closes {
		drift *= 1.0008
		closes[i] = (closes[i]-1000)*2 + 1000*drift
	}
	ks := mkKlines(closes, 5)
	res := EvaluateDirection(ks, DirectionConfig{Train: 1000, Test: 500, FeeRate: 0.001})
	if len(res.Folds) == 0 {
		t.Fatal("expected folds")
	}
	for _, f := range res.Folds {
		if f.Lookback <= 0 || f.Mode == "" {
			t.Fatalf("bad fold: %+v", f)
		}
	}
}

func TestParseLookbacks(t *testing.T) {
	got := ParseLookbacks("6, 12,abc,24")
	if len(got) != 3 || got[0] != 6 || got[1] != 12 || got[2] != 24 {
		t.Fatalf("got %v", got)
	}
}
