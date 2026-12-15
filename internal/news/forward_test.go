package news

import (
	"math"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func newsFuture(t0 time.Time, closes []float64) []exchange.Kline {
	out := make([]exchange.Kline, len(closes))
	for i, c := range closes {
		out[i] = exchange.Kline{OpenTime: t0.Add(time.Duration(i+1) * time.Hour), Close: c, Open: c, High: c, Low: c}
	}
	return out
}

func TestEvaluateSnapshotBullishAndBearish(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := newsFuture(t0, []float64{1010, 1020})
	bull := SnapshotPrediction{BarTime: t0, Symbol: "ETHUSDT", Horizon: 2, Price: 1000, Score: 0.5, Threshold: 0.15}
	out, ok := EvaluateSnapshot(bull, fut)
	if !ok || !out.Applicable || !out.Hit {
		t.Fatalf("bullish should hit on rising prices: %+v ok=%v", out, ok)
	}
	if math.Abs(out.ReturnPct-2) > 1e-9 || math.Abs(out.DirectionalReturnPct-2) > 1e-9 {
		t.Fatalf("returns = %v / %v", out.ReturnPct, out.DirectionalReturnPct)
	}

	bear := bull
	bear.Score = -0.5
	outBear, ok := EvaluateSnapshot(bear, fut)
	if !ok || !outBear.Applicable || outBear.Hit {
		t.Fatalf("bearish should miss on rising prices: %+v ok=%v", outBear, ok)
	}
	if outBear.DirectionalReturnPct >= 0 {
		t.Fatalf("bearish directional return should be negative: %v", outBear.DirectionalReturnPct)
	}
}

func TestEvaluateSnapshotNeutralAndInsufficient(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := newsFuture(t0, []float64{1005})
	neutral := SnapshotPrediction{BarTime: t0, Symbol: "ETHUSDT", Horizon: 1, Price: 1000, Score: 0.05, Threshold: 0.15}
	out, ok := EvaluateSnapshot(neutral, fut)
	if !ok || out.Applicable {
		t.Fatalf("neutral should not be applicable: %+v", out)
	}
	if _, ok := EvaluateSnapshot(neutral, fut[:0]); ok {
		t.Fatal("expected false without future bars")
	}
	// pre/equal bar ignored; horizon 2 with only 1 future bar is insufficient.
	pre := exchange.Kline{OpenTime: t0, Close: 999}
	neutral.Horizon = 2
	if _, ok := EvaluateSnapshot(neutral, append([]exchange.Kline{pre}, fut...)); ok {
		t.Fatal("expected false when only 1 future bar after BarTime for horizon 2")
	}
}

func TestSummarizeSnapshots(t *testing.T) {
	t0 := time.Unix(1700000000, 0).UTC()
	fut := newsFuture(t0, []float64{1010, 1020})
	bull := SnapshotPrediction{BarTime: t0, Symbol: "ETHUSDT", Horizon: 2, Price: 1000, Score: 0.5, Threshold: 0.15}
	bear := bull
	bear.Score = -0.5
	neutral := bull
	neutral.Score = 0
	ob, _ := EvaluateSnapshot(bull, fut)
	obr, _ := EvaluateSnapshot(bear, fut)
	on, _ := EvaluateSnapshot(neutral, fut)
	sum := SummarizeSnapshots([]SnapshotOutcome{ob, obr, on}, 0.001)
	if sum.Overall.N != 3 || sum.Overall.Applicable != 2 || sum.Overall.Hits != 1 {
		t.Fatalf("overall = %+v", sum.Overall)
	}
	if sum.Overall.HitRate != 50 || sum.Overall.BullishN != 1 || sum.Overall.BearishN != 1 || sum.Overall.NeutralN != 1 {
		t.Fatalf("counts = %+v", sum.Overall)
	}
	wantNet := (2.0 - 0.2) + (-2.0 - 0.2)
	if math.Abs(sum.Overall.AvgDirectionalNetPct-wantNet/2) > 1e-9 {
		t.Fatalf("avg net = %v, want %v", sum.Overall.AvgDirectionalNetPct, wantNet/2)
	}
	if sum.BySymbol["ETHUSDT"].N != 3 {
		t.Fatalf("by symbol = %+v", sum.BySymbol)
	}
}
