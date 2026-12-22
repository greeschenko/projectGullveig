package backtest

import (
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestRunStrategyAllStrategies(t *testing.T) {
	caseTests := []struct {
		name   string
		params map[string]any
		regime string
	}{
		{"grid", map[string]any{"priceRange": 4, "gridSize": 4, "tradeAmount": 0.1, "maxLossPct": 0, "shiftThresholdMultiplier": 0}, "range"},
		{"grid_guarded", map[string]any{"priceRange": 4, "gridSize": 4, "tradeAmount": 0.1, "lookback": 5, "maxTrendPct": 50, "maxVolPct": 50, "maxLossPct": 0, "shiftThresholdMultiplier": 0}, "range"},
		{"dca", map[string]any{"buyQuote": 100, "dropStepPct": 1, "takeProfitPct": 2, "buyOnInit": true}, "range"},
		{"momentum", map[string]any{"fastTicks": 3, "slowTicks": 8, "tradeQuote": 100, "thresholdPct": 0}, "trend_up"},
	}
	for _, tc := range caseTests {
		candles := SyntheticKlines(tc.regime, 150, 100, time.Hour)
		res, err := RunStrategy(candles, StrategySimConfig{
			Strategy: tc.name, Symbol: "TESTUSDT", Params: tc.params,
			BudgetQuote: 1000, BudgetBase: 1, FeeRate: 0.001,
		})
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if res.Bars != 150 || res.Strategy != tc.name || res.NetWorthEnd <= 0 {
			t.Fatalf("%s result = %+v", tc.name, res)
		}
	}
}

func TestRunStrategyFeeBufferIsolated(t *testing.T) {
	// Tight initial quote previously failed with "insufficient free quote for fee".
	candles := SyntheticKlines("range", 120, 100, time.Hour)
	res, err := RunStrategy(candles, StrategySimConfig{
		Strategy: "grid", Symbol: "TESTUSDT",
		Params:      map[string]any{"priceRange": 10, "gridSize": 10, "tradeAmount": 0.02, "maxLossPct": 0, "shiftThresholdMultiplier": 0},
		BudgetQuote: 50, BudgetBase: 0.2, FeeRate: 0.001,
	})
	if err != nil {
		t.Fatalf("tight-budget grid sim should not fail on fees: %v", err)
	}
	if res.Fees <= 0 || res.Bars != 120 {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunPortfolioCombinesStrategies(t *testing.T) {
	candles := SyntheticKlines("range", 130, 100, time.Hour)
	up := SyntheticKlines("trend_up", 130, 100, time.Hour)
	res, err := RunPortfolio(PortfolioBacktestConfig{
		FeeRate: 0.001,
		Candles: map[string][]exchange.Kline{"ETHUSDT": candles, "BTCUSDT": up},
		Allocations: []PortfolioAllocation{
			{Label: "eth-grid", Strategy: "grid", Symbol: "ETHUSDT", Params: map[string]any{"priceRange": 4, "gridSize": 4, "tradeAmount": 0.05, "maxLossPct": 0, "shiftThresholdMultiplier": 0}, BudgetQuote: 1000, BudgetBase: 0.5},
			{Label: "eth-mom", Strategy: "momentum", Symbol: "ETHUSDT", Params: map[string]any{"fastTicks": 3, "slowTicks": 8, "tradeQuote": 100}, BudgetQuote: 1000, BudgetBase: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Allocations) != 2 || res.Bars != 129 || res.InitialWorth <= 0 || len(res.Equity) != 129 {
		t.Fatalf("portfolio = %+v", res)
	}
	if _, ok := res.Correlations["eth-grid|eth-mom"]; !ok {
		t.Fatalf("missing correlation: %+v", res.Correlations)
	}
}
