package backtest

import (
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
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
