package forecast

import (
	"math"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestEwmaVolSeriesCausal(t *testing.T) {
	base := flatSeries(150, 1000)
	prefix := ewmaVolSeries(base)
	full := ewmaVolSeries(append(append([]float64{}, base...), 1200, 900, 1400, 500))
	if len(full) < len(prefix) {
		t.Fatal("short full series")
	}
	for i := range prefix {
		if math.Abs(prefix[i]-full[i]) > 1e-12 {
			t.Fatalf("series[%d] changed after appending future data: %v vs %v", i, prefix[i], full[i])
		}
	}
}

func TestAnalyzeCalibratedVolFields(t *testing.T) {
	// Build a series with varying volatility and realistic high/low ranges.
	n := 300
	ks := make([]exchange.Kline, n)
	price := 1000.0
	t0 := mkKlines([]float64{1}, 0)[0].OpenTime
	for i := 0; i < n; i++ {
		amp := 0.002 + 0.004*(0.5+0.5*math.Sin(float64(i)/15))
		r := amp * math.Sin(float64(i)*2.3)
		price *= 1 + r
		hi := price * (1 + amp*0.8)
		lo := price * (1 - amp*0.8)
		ks[i] = exchange.Kline{OpenTime: t0.Add(time.Duration(i) * time.Hour), Open: price, High: hi, Low: lo, Close: price, Volume: 100}
	}
	f := Analyze("ETHUSDT", "1h", ks, Params{FeeRate: 0.001})
	if f.VolForecastPct <= 0 || f.AbsVolForecastPct <= 0 || f.RangeForecastPct <= 0 {
		t.Fatalf("expected positive calibrated vol forecasts: %+v", f)
	}
	if f.AbsVolForecastPct > f.VolForecastPct*2.1 || f.AbsVolForecastPct < f.VolForecastPct*0.29 {
		t.Fatalf("abs calibration out of bounds: abs=%v sigma=%v", f.AbsVolForecastPct, f.VolForecastPct)
	}
	if f.RangeForecastPct < f.AbsVolForecastPct {
		t.Fatalf("range forecast %v should exceed abs forecast %v", f.RangeForecastPct, f.AbsVolForecastPct)
	}

	vm := EvaluateVolatility(ks, 100)
	if vm.N == 0 {
		t.Fatal("expected vol evaluation samples")
	}
	if vm.AbsCorr < 0.1 || vm.RangeCorr < 0.1 {
		t.Fatalf("expected positive calibration correlation on varying-vol series: %+v", vm)
	}
}
