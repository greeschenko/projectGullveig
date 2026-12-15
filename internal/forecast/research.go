package forecast

import (
	"math"
	"strings"

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/market"
)

// GridResearchConfig controls causal evaluation of the regime filter on grid.
type GridResearchConfig struct {
	Window      int
	Context     int
	GridSize    int
	BudgetQuote float64
	BudgetBase  float64
	MaxAmount   float64
	FeeRate     float64
}

func (c GridResearchConfig) withDefaults() GridResearchConfig {
	if c.Window <= 0 {
		c.Window = 200
	}
	if c.Context <= 0 {
		c.Context = 200
	}
	if c.GridSize <= 0 {
		c.GridSize = 20
	}
	if c.BudgetQuote <= 0 {
		c.BudgetQuote = 1000
	}
	if c.BudgetBase <= 0 {
		c.BudgetBase = 0.5
	}
	if c.MaxAmount <= 0 {
		c.MaxAmount = 0.01
	}
	if c.FeeRate <= 0 {
		c.FeeRate = 0.001
	}
	return c
}

// GridBacktestResult aggregates window-by-window grid results. Skips leave the
// strategy flat (profit 0) while HoldProfit still tracks the counterfactual
// buy-and-hold over every window.
type GridBacktestResult struct {
	Windows        int     `json:"windows"`
	Traded         int     `json:"traded"`
	Skips          int     `json:"skips"`
	Wins           int     `json:"wins"`
	Profit         float64 `json:"profit"`
	HoldProfit     float64 `json:"holdProfit"`
	Alpha          float64 `json:"alpha"`
	Fills          int     `json:"fills"`
	MaxDrawdownPct float64 `json:"maxDrawdownPct"`
}

// GridFilterResearch compares adaptive grid always-on versus the causal
// forecast regime filter.
type GridFilterResearch struct {
	Always   GridBacktestResult `json:"always"`
	Filtered GridBacktestResult `json:"filtered"`
}

func gridResearchAmount(price float64, cfg GridResearchConfig) float64 {
	amt := (cfg.BudgetQuote * 0.5) / (price * float64(cfg.GridSize))
	amt = math.Floor(amt*1e6) / 1e6
	if amt <= 0 {
		return 0
	}
	if amt > cfg.MaxAmount {
		amt = cfg.MaxAmount
	}
	return amt
}

// EvaluateGridFilter runs a causal window backtest: each window is preceded by
// its own context slice (strictly prior bars), and the forecast is computed only
// from that context before the window is simulated.
func EvaluateGridFilter(ks []exchange.Kline, cfg GridResearchConfig) GridFilterResearch {
	cfg = cfg.withDefaults()
	var out GridFilterResearch
	if len(ks) < cfg.Context+cfg.Window {
		return out
	}

	runWindow := func(w []exchange.Kline, rangeWidth, amt float64, dst *GridBacktestResult) {
		res, err := backtest.RunGrid(w, backtest.SimConfig{
			GridSize: cfg.GridSize, TradeAmount: amt, FeeRate: cfg.FeeRate,
			BudgetQuote: cfg.BudgetQuote, BudgetBase: cfg.BudgetBase,
			PriceRange: rangeWidth,
		})
		if err != nil {
			dst.Skips++
			return
		}
		dst.Traded++
		dst.Profit += res.Profit
		dst.Fills += res.Fills
		if res.Profit > 0 {
			dst.Wins++
		}
		if res.MaxDrawdownPct > dst.MaxDrawdownPct {
			dst.MaxDrawdownPct = res.MaxDrawdownPct
		}
	}

	for start := cfg.Context; start+cfg.Window <= len(ks); start += cfg.Window {
		w := ks[start : start+cfg.Window]
		ctx := ks[start-cfg.Context : start]
		fc := Analyze("", "", ctx, Params{FeeRate: cfg.FeeRate, GridSize: cfg.GridSize})

		atr := fc.ATR
		firstPrice := w[0].Close
		lastPrice := w[len(w)-1].Close
		be := market.BreakEvenStep(firstPrice, cfg.FeeRate)
		amt := gridResearchAmount(firstPrice, cfg)
		baseOK := atr > 0 && atr >= be*1.05 && amt > 0
		priceRange := 0.0
		if baseOK {
			priceRange = market.SuggestStep(firstPrice, atr, cfg.FeeRate) * float64(cfg.GridSize)
		}
		holdProfit := cfg.BudgetBase * (lastPrice - firstPrice)

		out.Always.Windows++
		out.Always.HoldProfit += holdProfit
		if baseOK {
			runWindow(w, priceRange, amt, &out.Always)
		} else {
			out.Always.Skips++
		}

		out.Filtered.Windows++
		out.Filtered.HoldProfit += holdProfit
		if baseOK && fc.GridViable {
			runWindow(w, priceRange, amt, &out.Filtered)
		} else {
			out.Filtered.Skips++
		}
	}
	out.Always.Alpha = out.Always.Profit - out.Always.HoldProfit
	out.Filtered.Alpha = out.Filtered.Profit - out.Filtered.HoldProfit
	return out
}

// DirectionConfig controls a causal walk-forward test of a simple long/flat
// momentum/reversion forecast (spot-compatible: never shorts).
type DirectionConfig struct {
	Train     int
	Test      int
	Lookbacks []int
	FeeRate   float64
}

func (c DirectionConfig) withDefaults() DirectionConfig {
	if c.Train <= 0 {
		c.Train = 1500
	}
	if c.Test <= 0 {
		c.Test = 750
	}
	if len(c.Lookbacks) == 0 {
		c.Lookbacks = []int{6, 12, 24, 48, 72, 168}
	}
	if c.FeeRate <= 0 {
		c.FeeRate = 0.001
	}
	return c
}

// DirectionFold is one train-optimise / test-evaluate fold.
type DirectionFold struct {
	Fold         int     `json:"fold"`
	TrainStart   int     `json:"trainStart"`
	TestStart    int     `json:"testStart"`
	TestEnd      int     `json:"testEnd"`
	Lookback     int     `json:"lookback"`
	Mode         string  `json:"mode"`
	ISReturnPct  float64 `json:"isReturnPct"`
	OOSReturnPct float64 `json:"oosReturnPct"`
	BuyHoldPct   float64 `json:"buyHoldPct"`
	OOSTrades    int     `json:"oosTrades"`
}

// DirectionResult is the aggregate out-of-sample directional experiment.
type DirectionResult struct {
	Folds              []DirectionFold `json:"folds"`
	OOSCompoundPct     float64         `json:"oosCompoundPct"`
	BuyHoldCompoundPct float64         `json:"buyHoldCompoundPct"`
	OOSAlphaPct        float64         `json:"oosAlphaPct"`
	WinFolds           int             `json:"winFolds"`
	FeeRate            float64         `json:"feeRate"`
}

func runLongFlat(closes []float64, lookback int, mode string, fee float64) (retPct float64, trades int) {
	if lookback <= 0 || len(closes) <= lookback+1 {
		return 0, 0
	}
	equity := 1.0
	long := false
	for i := lookback; i < len(closes)-1; i++ {
		if closes[i-lookback] == 0 || closes[i] == 0 {
			continue
		}
		r := closes[i]/closes[i-lookback] - 1
		want := r > 0
		if mode == "reversion" {
			want = r < 0
		}
		if want != long {
			equity *= (1 - fee)
			if want {
				trades++
			}
			long = want
		}
		if long {
			equity *= closes[i+1] / closes[i]
		}
	}
	if long {
		equity *= (1 - fee)
	}
	return (equity - 1) * 100, trades
}

// EvaluateDirection performs rolling IS-opt -> OOS walk-forward over simple
// long/flat momentum and mean-reversion signals net of fees.
func EvaluateDirection(ks []exchange.Kline, cfg DirectionConfig) DirectionResult {
	cfg = cfg.withDefaults()
	res := DirectionResult{FeeRate: cfg.FeeRate}
	if len(ks) < cfg.Train+cfg.Test {
		return res
	}
	closes := make([]float64, len(ks))
	for i, k := range ks {
		closes[i] = k.Close
	}
	modes := []string{"momentum", "reversion"}

	oosComp := 1.0
	bhComp := 1.0
	fold := 0
	for start := 0; start+cfg.Train+cfg.Test <= len(closes); start += cfg.Test {
		trainStart := start
		testStart := start + cfg.Train
		testEnd := testStart + cfg.Test

		bestMode := "momentum"
		bestLB := cfg.Lookbacks[0]
		bestIS := math.Inf(-1)
		bestTrades := 0
		for _, lb := range cfg.Lookbacks {
			if lb >= cfg.Train {
				continue
			}
			for _, mode := range modes {
				ret, tr := runLongFlat(closes[trainStart:testStart], lb, mode, cfg.FeeRate)
				if tr >= 2 && ret > bestIS {
					bestIS = ret
					bestMode = mode
					bestLB = lb
					bestTrades = tr
				}
			}
		}
		if math.IsInf(bestIS, -1) {
			continue
		}
		_ = bestTrades
		// OOS evaluation warms up with only prior bars, then trades the test window.
		oosSlice := closes[testStart-bestLB : testEnd]
		oosRet, oosTrades := runLongFlat(oosSlice, bestLB, bestMode, cfg.FeeRate)
		bh := (closes[testEnd-1]/closes[testStart] - 1) * 100

		res.Folds = append(res.Folds, DirectionFold{
			Fold: fold, TrainStart: trainStart, TestStart: testStart, TestEnd: testEnd,
			Lookback: bestLB, Mode: bestMode, ISReturnPct: bestIS,
			OOSReturnPct: oosRet, BuyHoldPct: bh, OOSTrades: oosTrades,
		})
		oosComp *= 1 + oosRet/100
		bhComp *= 1 + bh/100
		if oosRet > 0 {
			res.WinFolds++
		}
		fold++
	}
	res.OOSCompoundPct = (oosComp - 1) * 100
	res.BuyHoldCompoundPct = (bhComp - 1) * 100
	res.OOSAlphaPct = res.OOSCompoundPct - res.BuyHoldCompoundPct
	return res
}

// ParseLookbacks is a helper for CLI flags ("6,12,24").
func ParseLookbacks(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n := 0
		for _, r := range part {
			if r < '0' || r > '9' {
				n = 0
				break
			}
			n = n*10 + int(r-'0')
		}
		if n > 0 {
			out = append(out, n)
		}
	}
	return out
}
