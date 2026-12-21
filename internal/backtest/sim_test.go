package backtest

import (
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
)

func simCandles() []exchange.Kline {
	return []exchange.Kline{
		{Open: 2000, High: 2000, Low: 2000, Close: 2000},
		{Open: 2000, High: 2001, Low: 1989, Close: 1995},
		{Open: 1995, High: 2011, Low: 1994, Close: 2005},
		{Open: 2005, High: 2021, Low: 2004, Close: 2015},
	}
}

func baseSimCfg(fee float64) SimConfig {
	return SimConfig{
		GridSize: 4, TradeAmount: 0.01, FeeRate: fee,
		BudgetQuote: 10000, BudgetBase: 1, PriceRange: 40,
	}
}

func TestRunGridOscillationProfitableNoFees(t *testing.T) {
	res, err := RunGrid(simCandles(), baseSimCfg(0))
	if err != nil {
		t.Fatal(err)
	}
	if res.Fills == 0 || res.Buys == 0 || res.Sells == 0 {
		t.Fatalf("expected buys and sells, got fills=%d b=%d s=%d", res.Fills, res.Buys, res.Sells)
	}
	if res.Realized <= 0 {
		t.Fatalf("expected positive realized (no fees), got %v", res.Realized)
	}
	if res.Fees != 0 {
		t.Fatalf("fees should be 0, got %v", res.Fees)
	}
}

func TestRunGridFeesApplied(t *testing.T) {
	res, err := RunGrid(simCandles(), baseSimCfg(0.001))
	if err != nil {
		t.Fatal(err)
	}
	if res.Fills == 0 {
		t.Fatal("expected fills")
	}
	if res.Fees <= 0 {
		t.Fatalf("expected positive fees, got %v", res.Fees)
	}
}

func TestRunGridShort(t *testing.T) {
	if _, err := RunGrid(nil, baseSimCfg(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGrid([]exchange.Kline{{Close: 2000}}, baseSimCfg(0)); err != nil {
		t.Fatal(err)
	}
}

func TestRunGridProtectionShiftsAndPauses(t *testing.T) {
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	candles := []exchange.Kline{
		{OpenTime: base, Open: 2000, High: 2000, Low: 2000, Close: 2000},
		{OpenTime: base.Add(time.Hour), Open: 2000, High: 2000, Low: 1500, Close: 1500},
		{OpenTime: base.Add(2 * time.Hour), Open: 1500, High: 1500, Low: 1200, Close: 1200},
	}
	cfg := SimConfig{
		GridSize: 4, TradeAmount: 0.01, FeeRate: 0, BudgetQuote: 1000, BudgetBase: 1, PriceRange: 100,
		Protection: strategy.GridProtection{
			MaxLossPct: 5, MaxShifts: 1, ShiftThresholdMultiplier: 0,
			PriceChangeThreshold: 0, PauseDuration: 0, MinShiftInterval: 0,
		},
	}
	res, err := RunGrid(candles, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.ProtectionShifts != 1 || res.ProtectionPauses != 1 {
		t.Fatalf("protection events shifts=%d pauses=%d, want 1/1", res.ProtectionShifts, res.ProtectionPauses)
	}
	out, err := RunGridResult(candles, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if out.ProtectionShifts != 1 || out.ProtectionPauses != 1 || out.NetWorthEnd == 0 {
		t.Fatalf("adapter result = %+v", out)
	}
	// Without protection the same crash produces no shifts/pauses.
	cfg.Protection = strategy.GridProtection{}
	plain, err := RunGrid(candles, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plain.ProtectionShifts != 0 || plain.ProtectionPauses != 0 {
		t.Fatalf("plain protection events = %+v", plain)
	}
}
