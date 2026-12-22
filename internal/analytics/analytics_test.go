package analytics

import (
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/store"
)

func TestComputePortfolioAnalytics(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	trades := []store.TradeRecord{
		{ID: 1, RunID: "run-1", BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 100, Qty: 1, Fee: 0.1, TS: t0},
		{ID: 2, RunID: "run-1", BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 110, Qty: 1, Fee: 0.11, TS: t0.Add(10 * time.Minute)},
		{ID: 3, RunID: "run-2", BotID: "bot-2", Symbol: "BTCUSDT", Side: "BUY", Price: 100, Qty: 2, Fee: 0.2, TS: t0.Add(5 * time.Minute)},
		{ID: 4, RunID: "run-2", BotID: "bot-2", Symbol: "BTCUSDT", Side: "SELL", Price: 95, Qty: 2, Fee: 0.19, TS: t0.Add(20 * time.Minute)},
	}
	runs := []store.BotRecord{
		{ID: "bot-1", RunID: "run-1", Symbol: "ETHUSDT", Strategy: "grid"},
		{ID: "bot-2", RunID: "run-2", Symbol: "BTCUSDT", Strategy: "momentum"},
	}
	rep := Compute(trades, runs, "day", time.Time{}, t0.Add(time.Hour))
	if rep.Totals.Trades != 4 || rep.Totals.Sells != 2 || rep.Totals.Winners != 1 || rep.Totals.Losers != 1 {
		t.Fatalf("totals = %+v", rep.Totals)
	}
	if !approxF(rep.Totals.Fees, 0.6) || !approxF(rep.Totals.RealizedGross, 0) || !approxF(rep.Totals.RealizedNet, -0.6) {
		t.Fatalf("fees/realized = %+v", rep.Totals)
	}
	if len(rep.Runs) != 2 || len(rep.ByStrategy) != 2 || len(rep.BySymbol) != 2 {
		t.Fatalf("grouping runs=%d strat=%d sym=%d", len(rep.Runs), len(rep.ByStrategy), len(rep.BySymbol))
	}
	if rep.Runs[0].AvgHoldingSeconds != 600 || rep.Runs[1].AvgHoldingSeconds != 900 {
		t.Fatalf("holding time = %v / %v", rep.Runs[0].AvgHoldingSeconds, rep.Runs[1].AvgHoldingSeconds)
	}
}

func approxF(a, b float64) bool {
	if a-b > 1e-9 || b-a > 1e-9 {
		return false
	}
	return true
}
