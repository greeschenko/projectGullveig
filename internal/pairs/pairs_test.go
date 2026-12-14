package pairs

import (
	"math"
	"math/rand"
	"testing"
)

func cointegrated(n int, seed int64) ([]float64, []float64) {
	rng := rand.New(rand.NewSource(seed))
	a := make([]float64, n)
	b := make([]float64, n)
	lb := 0.0
	ou := 0.0
	for i := 0; i < n; i++ {
		lb += rng.NormFloat64() * 0.01
		ou = 0.9*ou + rng.NormFloat64()*0.002
		b[i] = math.Exp(lb)
		a[i] = math.Exp(lb + ou)
	}
	return a, b
}

func TestPairsCointegratedProfitable(t *testing.T) {
	a, b := cointegrated(2000, 42)
	res := Run(a, b, Params{
		Lookback: 100, EntryZ: 2, ExitZ: 0.3, StopZ: 4,
		FeeRate: 0.0005, Capital: 1000, PeriodsPerYear: 8760,
	})
	if res.Trades == 0 {
		t.Fatal("expected trades on cointegrated series")
	}
	if res.ReturnPct <= 0 {
		t.Fatalf("expected positive return on cointegrated series, got %.4f%%", res.ReturnPct)
	}
}

func TestPairsShortInput(t *testing.T) {
	res := Run([]float64{1, 2}, []float64{1}, Params{Lookback: 10, Capital: 1000})
	if res.ReturnPct != 0 || res.Trades != 0 {
		t.Fatalf("short input should yield zero result: %+v", res)
	}
}

func TestPairsIndependentFinite(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	a := make([]float64, 1000)
	b := make([]float64, 1000)
	la, lb := 0.0, 0.0
	for i := 0; i < len(a); i++ {
		la += rng.NormFloat64() * 0.01
		lb += rng.NormFloat64() * 0.01
		a[i] = math.Exp(la)
		b[i] = math.Exp(lb)
	}
	res := Run(a, b, Params{Lookback: 100, EntryZ: 2, ExitZ: 0.3, StopZ: 4, FeeRate: 0.0005, Capital: 1000})
	if math.IsNaN(res.ReturnPct) || math.IsInf(res.ReturnPct, 0) {
		t.Fatalf("return not finite: %v", res.ReturnPct)
	}
}

func TestSignal(t *testing.T) {
	a, b := cointegrated(500, 42)
	z, beta, ok := Signal(a, b, Params{Lookback: 100})
	if !ok {
		t.Fatal("expected ok signal")
	}
	if math.IsNaN(z) || math.IsNaN(beta) {
		t.Fatal("NaN in signal")
	}
	if beta < 0.5 || beta > 1.5 {
		t.Fatalf("unexpected beta %v (expected ~1)", beta)
	}
	if _, _, ok := Signal(a[:10], b[:10], Params{Lookback: 100}); ok {
		t.Fatal("short input should not produce signal")
	}
}
