package market

import (
	"math"

	"greeschenko/projectGullveig/internal/exchange"
)

// Stats summarizes a symbol's recent market behavior.
type Stats struct {
	Symbol     string  `json:"symbol"`
	LastPrice  float64 `json:"lastPrice"`
	Volatility float64 `json:"volatility"` // stdev of simple returns
	ATR        float64 `json:"atr"`        // average true range
	TrendPct   float64 `json:"trendPct"`   // (last-first)/first * 100
	RangePct   float64 `json:"rangePct"`   // (maxHigh-minLow)/lastClose * 100
	Volume     float64 `json:"volume"`     // summed base volume
	SpreadPct  float64 `json:"spreadPct"`  // (ask-bid)/mid * 100, set separately
	Bars       int     `json:"bars"`
}

// Summarize computes Stats from a kline series.
func Summarize(symbol string, klines []exchange.Kline) Stats {
	s := Stats{Symbol: symbol, Bars: len(klines)}
	if len(klines) == 0 {
		return s
	}
	closes := make([]float64, len(klines))
	for i, k := range klines {
		closes[i] = k.Close
		s.Volume += k.Volume
	}
	s.LastPrice = closes[len(closes)-1]
	s.Volatility = Volatility(closes)
	s.ATR = ATR(klines, 14)
	s.TrendPct = TrendPct(closes)
	s.RangePct = RangePct(klines)
	return s
}

// SpreadPct is (ask-bid)/mid * 100.
func SpreadPct(bid, ask float64) float64 {
	mid := (bid + ask) / 2
	if mid == 0 {
		return 0
	}
	return (ask - bid) / mid * 100
}

// BreakEvenStep is the minimum grid step that is profitable after per-side
// fees: step > 2*feeRate*price (quantity cancels out).
func BreakEvenStep(price, feeRate float64) float64 {
	if price <= 0 || feeRate <= 0 {
		return 0
	}
	return 2 * feeRate * price
}

// SuggestStep returns a fee-aware grid step that is comfortably above
// break-even yet not larger than the typical candle range (atr). If atr is too
// small to cover fees, it returns break-even*1.05 (grid not viable in that
// regime).
func SuggestStep(price, atr, feeRate float64) float64 {
	be := BreakEvenStep(price, feeRate)
	if be <= 0 {
		return 0
	}
	target := be * 1.5
	if atr > 0 {
		if atr < be*1.05 {
			return be * 1.05
		}
		if target > atr {
			target = atr
		}
	}
	return target
}

// SuggestGrid derives a grid width from SuggestStep for a given number of steps.
func SuggestGrid(price, atr, feeRate float64, gridSize int) (priceRange, step float64) {
	if gridSize <= 0 {
		gridSize = 20
	}
	step = SuggestStep(price, atr, feeRate)
	return step * float64(gridSize), step
}

// Volatility is the population standard deviation of simple returns.
func Volatility(closes []float64) float64 {
	if len(closes) < 2 {
		return 0
	}
	returns := make([]float64, 0, len(closes)-1)
	for i := 1; i < len(closes); i++ {
		if closes[i-1] == 0 {
			continue
		}
		returns = append(returns, (closes[i]-closes[i-1])/closes[i-1])
	}
	if len(returns) == 0 {
		return 0
	}
	var sum float64
	for _, r := range returns {
		sum += r
	}
	mean := sum / float64(len(returns))
	var variance float64
	for _, r := range returns {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(returns))
	return math.Sqrt(variance)
}

// TrendPct is the percentage change from the first to the last close.
func TrendPct(closes []float64) float64 {
	if len(closes) < 2 || closes[0] == 0 {
		return 0
	}
	return (closes[len(closes)-1] - closes[0]) / closes[0] * 100
}

// RangePct is the high-low range as a percentage of the last close.
func RangePct(klines []exchange.Kline) float64 {
	if len(klines) == 0 {
		return 0
	}
	maxHigh, minLow := klines[0].High, klines[0].Low
	for _, k := range klines {
		if k.High > maxHigh {
			maxHigh = k.High
		}
		if k.Low < minLow {
			minLow = k.Low
		}
	}
	last := klines[len(klines)-1].Close
	if last == 0 {
		return 0
	}
	return (maxHigh - minLow) / last * 100
}

// ATR computes the average true range over the last `period` bars. A period
// <= 0 uses all available bars.
func ATR(klines []exchange.Kline, period int) float64 {
	if len(klines) < 2 {
		return 0
	}
	trs := make([]float64, 0, len(klines)-1)
	for i := 1; i < len(klines); i++ {
		h, l, prevClose := klines[i].High, klines[i].Low, klines[i-1].Close
		tr := math.Max(h-l, math.Max(math.Abs(h-prevClose), math.Abs(l-prevClose)))
		trs = append(trs, tr)
	}
	if len(trs) == 0 {
		return 0
	}
	if period <= 0 || period > len(trs) {
		period = len(trs)
	}
	var sum float64
	for _, tr := range trs[len(trs)-period:] {
		sum += tr
	}
	return sum / float64(period)
}
