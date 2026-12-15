package forecast

import (
	"fmt"
	"math"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/market"
)

// Regime labels returned by Analyze.
const (
	RegimeUnknown   = "unknown"
	RegimeRange     = "range"
	RegimeLowVol    = "low_vol"
	RegimeHighVol   = "high_vol"
	RegimeTrendUp   = "trend_up"
	RegimeTrendDown = "trend_down"
)

// Direction labels (weak causal momentum heuristic).
const (
	DirectionUp   = "up"
	DirectionDown = "down"
	DirectionFlat = "flat"
)

// Params controls the causal forecast. Zero values use defaults.
type Params struct {
	TrendLookback     int     // bars used to measure trend and direction
	VolLookback       int     // bars used for realized volatility
	FeeRate           float64 // per-side fee fraction for grid viability
	GridSize          int     // grid steps for suggested priceRange
	TrendZThreshold   float64 // |trendZ| above which a trend regime is declared
	HighVolPercentile float64 // vol percentile at/above which regime is high_vol
}

func (p Params) withDefaults() Params {
	if p.TrendLookback <= 0 {
		p.TrendLookback = 48
	}
	if p.VolLookback <= 0 {
		p.VolLookback = 100
	}
	if p.FeeRate <= 0 {
		p.FeeRate = 0.001
	}
	if p.GridSize <= 0 {
		p.GridSize = 20
	}
	if p.TrendZThreshold <= 0 {
		p.TrendZThreshold = 1.5
	}
	if p.HighVolPercentile <= 0 || p.HighVolPercentile > 1 {
		p.HighVolPercentile = 0.85
	}
	return p
}

// Forecast is a causal point-in-time market regime/volatility estimate.
type Forecast struct {
	Symbol              string    `json:"symbol"`
	Interval            string    `json:"interval,omitempty"`
	AsOf                time.Time `json:"asOf"`
	Bars                int       `json:"bars"`
	LastPrice           float64   `json:"lastPrice"`
	ATR                 float64   `json:"atr"`
	RealizedVolPct      float64   `json:"realizedVolPct"`
	VolForecastPct      float64   `json:"volForecastPct"`
	VolPercentile       float64   `json:"volPercentile"`
	TrendPct            float64   `json:"trendPct"`
	TrendZ              float64   `json:"trendZ"`
	Regime              string    `json:"regime"`
	GridViable          bool      `json:"gridViable"`
	BreakEvenStep       float64   `json:"breakEvenStep"`
	SuggestedStep       float64   `json:"suggestedStep"`
	SuggestedPriceRange float64   `json:"suggestedPriceRange"`
	Direction           string    `json:"direction"`
	DirectionScore      float64   `json:"directionScore"`
	Confidence          float64   `json:"confidence"`
	Reason              string    `json:"reason"`
}

const minBars = 20

// Analyze computes a causal forecast from historical klines. It never looks at
// anything beyond the last candle in ks, so callers can evaluate it safely in a
// backtest by passing only the prefix known at that time.
func Analyze(symbol, interval string, ks []exchange.Kline, p Params) Forecast {
	p = p.withDefaults()
	f := Forecast{
		Symbol:    symbol,
		Interval:  interval,
		Regime:    RegimeUnknown,
		Direction: DirectionFlat,
		Bars:      len(ks),
	}
	if len(ks) == 0 {
		f.Reason = "no candles"
		return f
	}
	f.AsOf = ks[len(ks)-1].OpenTime
	f.LastPrice = ks[len(ks)-1].Close
	if len(ks) < minBars {
		f.Reason = fmt.Sprintf("insufficient history: %d bars (need %d)", len(ks), minBars)
		return f
	}

	closes := make([]float64, len(ks))
	for i, k := range ks {
		closes[i] = k.Close
	}

	f.ATR = market.ATR(ks, 14)
	f.RealizedVolPct = recentVol(closes, p.VolLookback) * 100
	f.VolForecastPct = ewmaVol(closes) * 100
	f.VolPercentile = volPercentile(closes, p.VolLookback)

	tl := p.TrendLookback
	if tl > len(closes)-1 {
		tl = len(closes) - 1
	}
	start := closes[len(closes)-1-tl]
	if start != 0 {
		f.TrendPct = (closes[len(closes)-1] - start) / start * 100
	}
	sigmaPct := f.VolForecastPct * math.Sqrt(float64(tl))
	if sigmaPct > 0 {
		f.TrendZ = f.TrendPct / sigmaPct
	}

	switch {
	case f.TrendZ >= p.TrendZThreshold:
		f.Regime = RegimeTrendUp
	case f.TrendZ <= -p.TrendZThreshold:
		f.Regime = RegimeTrendDown
	case f.VolPercentile >= p.HighVolPercentile:
		f.Regime = RegimeHighVol
	case f.VolPercentile <= 0.2:
		f.Regime = RegimeLowVol
	default:
		f.Regime = RegimeRange
	}

	f.BreakEvenStep = market.BreakEvenStep(f.LastPrice, p.FeeRate)
	f.SuggestedPriceRange, f.SuggestedStep = market.SuggestGrid(f.LastPrice, f.ATR, p.FeeRate, p.GridSize)
	atrOK := f.ATR > 0 && f.ATR >= f.BreakEvenStep*1.05
	regimeOK := f.Regime != RegimeTrendUp && f.Regime != RegimeTrendDown && f.Regime != RegimeHighVol && f.Regime != RegimeLowVol
	f.GridViable = atrOK && regimeOK && f.VolPercentile < p.HighVolPercentile

	// Weak causal direction heuristic: sign of risk-adjusted trend.
	if f.TrendZ > 0 {
		f.DirectionScore = math.Min(1, f.TrendZ/2)
	} else {
		f.DirectionScore = math.Max(-1, f.TrendZ/2)
	}
	switch {
	case f.DirectionScore >= 0.15:
		f.Direction = DirectionUp
	case f.DirectionScore <= -0.15:
		f.Direction = DirectionDown
	default:
		f.Direction = DirectionFlat
	}
	f.Confidence = math.Min(1, math.Abs(f.TrendZ)/2) * (1 - 0.3*f.VolPercentile)

	parts := []string{
		fmt.Sprintf("atr=%.2f breakEven=%.2f", f.ATR, f.BreakEvenStep),
		fmt.Sprintf("trendZ=%+.2f (%.2f%%)", f.TrendZ, f.TrendPct),
		fmt.Sprintf("vol=%.2f%% pctl=%.0f%%", f.VolForecastPct, f.VolPercentile*100),
	}
	if !atrOK {
		parts = append(parts, "grid not viable: ATR below fee break-even")
	} else if !regimeOK {
		parts = append(parts, "grid paused: unfavorable regime "+f.Regime)
	} else {
		parts = append(parts, "grid viable")
	}
	f.Reason = joinReason(parts)
	return f
}

func joinReason(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "; "
		}
		out += p
	}
	return out
}

func recentVol(closes []float64, lookback int) float64 {
	if len(closes) < 2 {
		return 0
	}
	if lookback > len(closes)-1 {
		lookback = len(closes) - 1
	}
	if lookback < 2 {
		lookback = len(closes) - 1
	}
	ret := make([]float64, 0, lookback)
	for i := len(closes) - lookback; i < len(closes); i++ {
		if closes[i-1] == 0 {
			continue
		}
		ret = append(ret, (closes[i]-closes[i-1])/closes[i-1])
	}
	if len(ret) == 0 {
		return 0
	}
	var sum float64
	for _, r := range ret {
		sum += r
	}
	mean := sum / float64(len(ret))
	var variance float64
	for _, r := range ret {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(ret))
	return math.Sqrt(variance)
}

// ewmaVol returns the per-bar EWMA volatility (lambda=0.94).
func ewmaVol(closes []float64) float64 {
	if len(closes) < 2 {
		return 0
	}
	const lambda = 0.94
	var variance float64
	first := true
	for i := 1; i < len(closes); i++ {
		if closes[i-1] == 0 {
			continue
		}
		r := (closes[i] - closes[i-1]) / closes[i-1]
		if first {
			variance = r * r
			first = false
		} else {
			variance = lambda*variance + (1-lambda)*r*r
		}
	}
	return math.Sqrt(variance)
}

// volPercentile returns the percentile (0..1) of the latest rolling volatility
// versus earlier rolling windows in the same history.
func volPercentile(closes []float64, lookback int) float64 {
	if len(closes) < 10 {
		return 0.5
	}
	if lookback < 2 {
		lookback = 2
	}
	var vals []float64
	for end := lookback + 1; end <= len(closes); end++ {
		v := recentVol(closes[:end], lookback)
		vals = append(vals, v)
	}
	if len(vals) < 2 {
		return 0.5
	}
	cur := vals[len(vals)-1]
	hist := vals[:len(vals)-1]
	le := 0
	for _, v := range hist {
		if v <= cur {
			le++
		}
	}
	return float64(le) / float64(len(hist))
}

// Series computes a causal forecast at every bar using only the prefix up to
// that bar. Useful for verifying that no future information leaks into Analyze.
func Series(symbol, interval string, ks []exchange.Kline, p Params) []Forecast {
	out := make([]Forecast, len(ks))
	for i := range ks {
		if i+1 < minBars {
			out[i] = Analyze(symbol, interval, ks[:i+1], p)
			continue
		}
		out[i] = Analyze(symbol, interval, ks[:i+1], p)
	}
	return out
}
