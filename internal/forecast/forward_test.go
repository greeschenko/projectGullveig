package forecast

import (
	"math"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func futureBars(t0 time.Time, closes []float64) []exchange.Kline {
	out := make([]exchange.Kline, len(closes))
	for i, c := range closes {
		out[i] = exchange.Kline{
			OpenTime: t0.Add(time.Duration(i+1) * time.Hour),
			Open:     c, High: c + 2, Low: c - 2, Close: c, Volume: 100,
		}
	}
	return out
}

func basePrediction(t0 time.Time) Prediction {
	return Prediction{
		Time: t0.Add(time.Hour), BarTime: t0, Symbol: "ETHUSDT", Interval: "1h",
		Horizon: 3, Price: 1000, Regime: RegimeRange, GridViable: true,
		Direction: DirectionUp, DirectionScore: 0.5, VolForecastPct: 0.5,
		SuggestedPriceRange: 60, SuggestedStep: 3,
	}
}

func TestEvaluatePredictionUpHit(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := futureBars(t0, []float64{1010, 1030, 1040})
	pred := basePrediction(t0)
	out, ok := EvaluatePrediction(pred, fut, ForwardConfig{Horizon: 3, FeeRate: 0.001})
	if !ok {
		t.Fatal("expected evaluation")
	}
	if !out.DirectionApplicable || !out.DirectionHit {
		t.Fatalf("expected up hit: %+v", out)
	}
	if math.Abs(out.ReturnPct-4.0) > 1e-9 {
		t.Fatalf("return = %v, want 4%%", out.ReturnPct)
	}
	if out.EvalBarTime != fut[2].OpenTime {
		t.Fatalf("eval bar time = %v", out.EvalBarTime)
	}
	if out.GridFills <= 0 || out.GridProfit == 0 {
		t.Fatalf("expected grid simulation activity: %+v", out)
	}
	if out.NextAbsReturnPct <= 0 || out.NextRangePct <= 0 {
		t.Fatalf("expected next-bar vol outcomes: %+v", out)
	}
}

func TestEvaluatePredictionDownAndFlat(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := futureBars(t0, []float64{990, 980, 970})
	pred := basePrediction(t0)
	pred.Direction = DirectionDown
	out, ok := EvaluatePrediction(pred, fut, ForwardConfig{Horizon: 3})
	if !ok || !out.DirectionApplicable || !out.DirectionHit {
		t.Fatalf("down prediction should hit: %+v ok=%v", out, ok)
	}
	pred.Direction = DirectionFlat
	out, ok = EvaluatePrediction(pred, fut, ForwardConfig{Horizon: 3})
	if !ok || out.DirectionApplicable {
		t.Fatalf("flat should not be direction-applicable: %+v", out)
	}
}

func TestEvaluatePredictionInsufficientFuture(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := futureBars(t0, []float64{1001, 1002})
	if _, ok := EvaluatePrediction(basePrediction(t0), fut, ForwardConfig{Horizon: 3}); ok {
		t.Fatal("expected false with too few future bars")
	}
	// Bars before/at BarTime must be ignored.
	old := []exchange.Kline{{OpenTime: t0, Open: 1000, High: 1000, Low: 1000, Close: 1000}}
	if _, ok := EvaluatePrediction(basePrediction(t0), append(old, fut...), ForwardConfig{Horizon: 3}); ok {
		t.Fatal("expected false when only pre-bar and 2 future bars")
	}
}

func TestPredictionFromForecastAndSummary(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	f := Forecast{AsOf: t0, LastPrice: 1000, Regime: RegimeRange, GridViable: true, Direction: DirectionUp}
	pred := PredictionFromForecast(t0.Add(2*time.Hour), "ETHUSDT", "1h", 3, f)
	if pred.BarTime != t0 || pred.Horizon != 3 || pred.Price != 1000 {
		t.Fatalf("prediction = %+v", pred)
	}
	fut := futureBars(t0, []float64{1010, 1020, 1030})
	o1, _ := EvaluatePrediction(pred, fut, ForwardConfig{Horizon: 3})
	pred2 := basePrediction(t0)
	pred2.Direction = DirectionDown
	o2, _ := EvaluatePrediction(pred2, fut, ForwardConfig{Horizon: 3})
	sum := SummarizeForward([]Outcome{o1, o2})
	if sum.Overall.N != 2 || sum.Overall.DirectionN != 2 || sum.Overall.DirectionHits != 1 {
		t.Fatalf("summary overall = %+v", sum.Overall)
	}
	if sum.ByRegime[RegimeRange].N != 2 {
		t.Fatalf("by regime = %+v", sum.ByRegime)
	}
	if sum.ByViable["viable"].N != 2 {
		t.Fatalf("by viable = %+v", sum.ByViable)
	}
}
