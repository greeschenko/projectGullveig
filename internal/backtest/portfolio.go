package backtest

import (
	"fmt"
	"math"
	"strings"

	"greeschenko/projectGullveig/internal/exchange"
)

// PortfolioAllocation describes one strategy/symbol leg of a portfolio sim.
type PortfolioAllocation struct {
	Label       string         `json:"label"`
	Strategy    string         `json:"strategy"`
	Symbol      string         `json:"symbol"`
	Params      map[string]any `json:"params,omitempty"`
	BudgetQuote float64        `json:"budgetQuote,omitempty"`
	BudgetBase  float64        `json:"budgetBase,omitempty"`
}

// PortfolioBacktestConfig controls a multi-strategy portfolio simulation.
type PortfolioBacktestConfig struct {
	Allocations []PortfolioAllocation
	FeeRate     float64
	Candles     map[string][]exchange.Kline
}

// PortfolioSimResult aggregates multiple strategy simulations over shared
// capital and time axis.
type PortfolioSimResult struct {
	Allocations    []StrategySimResult `json:"allocations"`
	InitialWorth   float64             `json:"initialWorth"`
	FinalWorth     float64             `json:"finalWorth"`
	Profit         float64             `json:"profit"`
	ReturnPct      float64             `json:"returnPct"`
	MaxDrawdownPct float64             `json:"maxDrawdownPct"`
	MaxDrawdown    float64             `json:"maxDrawdown"`
	Equity         []float64           `json:"equity"`
	Correlations   map[string]float64  `json:"correlations"`
	Bars           int                 `json:"bars"`
	Invariant      string              `json:"invariant,omitempty"`
}

// RunPortfolio runs each allocation independently with its own budget on the
// provided candles, then combines equity curves into one portfolio series and
// computes pairwise return correlations (causal, no lookahead).
func RunPortfolio(cfg PortfolioBacktestConfig) (PortfolioSimResult, error) {
	res := PortfolioSimResult{Correlations: map[string]float64{}, Invariant: "portfolio profit = sum leg profits; initial worth = sum leg initial worth"}
	if len(cfg.Allocations) == 0 {
		return res, fmt.Errorf("at least one allocation is required")
	}
	minLen := 0
	for i, a := range cfg.Allocations {
		candles := cfg.Candles[a.Symbol]
		if len(candles) < 2 {
			return res, fmt.Errorf("allocation %d: no candles for symbol %s", i, a.Symbol)
		}
		bq := a.BudgetQuote
		if bq <= 0 {
			bq = 10000
		}
		sim, err := RunStrategy(candles, StrategySimConfig{
			Strategy: a.Strategy, Symbol: a.Symbol, Params: a.Params,
			BudgetQuote: bq, BudgetBase: a.BudgetBase, FeeRate: cfg.FeeRate,
		})
		if err != nil {
			return res, fmt.Errorf("allocation %s: %w", a.Label, err)
		}
		if minLen == 0 || len(sim.Equity) < minLen {
			minLen = len(sim.Equity)
		}
		res.Allocations = append(res.Allocations, sim)
	}
	if minLen == 0 {
		return res, fmt.Errorf("no simulated bars")
	}
	// Trim all legs to the common number of bars from the start.
	for i := range res.Allocations {
		sim := &res.Allocations[i]
		if len(sim.Equity) > minLen {
			sim.Equity = sim.Equity[:minLen]
		}
		res.InitialWorth += sim.InitWorth
	}
	res.Bars = minLen
	equity := make([]float64, minLen)
	for _, sim := range res.Allocations {
		for i := 0; i < minLen; i++ {
			equity[i] += sim.Equity[i]
		}
	}
	res.Equity = equity
	res.FinalWorth = equity[len(equity)-1]
	res.Profit = res.FinalWorth - res.InitialWorth
	if res.InitialWorth > 0 {
		res.ReturnPct = res.Profit / res.InitialWorth * 100
	}
	res.MaxDrawdown, res.MaxDrawdownPct = drawdowns(equity)

	// Pairwise correlations of per-bar equity returns.
	returns := make([][]float64, len(res.Allocations))
	labels := make([]string, len(res.Allocations))
	for j, sim := range res.Allocations {
		label := cfg.Allocations[j].Label
		if label == "" {
			label = cfg.Allocations[j].Strategy + ":" + cfg.Allocations[j].Symbol
		}
		labels[j] = label
		r := make([]float64, 0, minLen)
		for i := 1; i < minLen; i++ {
			prev := sim.Equity[i-1]
			if prev != 0 {
				r = append(r, (sim.Equity[i]-prev)/prev)
			} else {
				r = append(r, 0)
			}
		}
		returns[j] = r
	}
	for a := 0; a < len(res.Allocations); a++ {
		for b := a + 1; b < len(res.Allocations); b++ {
			if len(returns[a]) == 0 || len(returns[a]) != len(returns[b]) {
				continue
			}
			res.Correlations[labels[a]+"|"+labels[b]] = pearson(returns[a], returns[b])
		}
	}
	return res, nil
}

func pearson(x, y []float64) float64 {
	n := len(x)
	if n == 0 || n != len(y) {
		return 0
	}
	var mx, my float64
	for i := 0; i < n; i++ {
		mx += x[i]
		my += y[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var num, dx, dy float64
	for i := 0; i < n; i++ {
		a, b := x[i]-mx, y[i]-my
		num += a * b
		dx += a * a
		dy += b * b
	}
	if dx == 0 || dy == 0 {
		return 0
	}
	return num / math.Sqrt(dx*dy)
}

var _ = strings.TrimSpace
