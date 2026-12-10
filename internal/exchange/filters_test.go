package exchange

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestSymbolFiltersRoundPrice(t *testing.T) {
	f := SymbolFilters{TickSize: 0.01}
	cases := map[float64]float64{
		1668.643: 1668.64,
		1668.646: 1668.65,
		1668.6:   1668.6,
	}
	for in, want := range cases {
		if got := f.RoundPrice(in); !almostEqual(got, want) {
			t.Errorf("RoundPrice(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestSymbolFiltersRoundQuantity(t *testing.T) {
	f := SymbolFilters{StepSize: 0.001}
	cases := map[float64]float64{
		0.0234: 0.023,
		0.0251: 0.025,
		0.02:   0.02,
	}
	for in, want := range cases {
		if got := f.RoundQuantity(in); !almostEqual(got, want) {
			t.Errorf("RoundQuantity(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestSymbolFiltersZeroStepIsNoop(t *testing.T) {
	f := SymbolFilters{}
	if got := f.RoundPrice(1.23456); got != 1.23456 {
		t.Errorf("RoundPrice with zero tick = %v, want passthrough", got)
	}
	if got := f.RoundQuantity(1.23456); got != 1.23456 {
		t.Errorf("RoundQuantity with zero step = %v, want passthrough", got)
	}
}

func TestSymbolFiltersNotionalOK(t *testing.T) {
	f := SymbolFilters{MinNotional: 5}
	if !f.NotionalOK(2000, 0.01) { // 20 >= 5
		t.Error("expected notional 20 to pass min 5")
	}
	if f.NotionalOK(100, 0.01) { // 1 < 5
		t.Error("expected notional 1 to fail min 5")
	}
	// zero min notional always passes
	z := SymbolFilters{}
	if !z.NotionalOK(0.001, 0.001) {
		t.Error("zero min notional should always pass")
	}
}

func TestMockGetSymbolFilters(t *testing.T) {
	m := NewMockClient()
	f, err := m.GetSymbolFilters(nil, "ETHUSDT")
	if err != nil {
		t.Fatalf("GetSymbolFilters failed: %v", err)
	}
	if f.TickSize <= 0 || f.StepSize <= 0 {
		t.Fatalf("expected positive tick/step, got %+v", f)
	}
}
