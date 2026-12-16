package forecast

import (
	"math"

	"greeschenko/projectGullveig/internal/exchange"
)

// ewmaVolSeries returns, for each index i, the per-bar EWMA volatility forecast
// for bar i+1 computed causally from closes up to and including bar i. The first
// entry (i=0) is zero because no return is available yet.
func ewmaVolSeries(closes []float64) []float64 {
	out := make([]float64, len(closes))
	if len(closes) < 2 {
		return out
	}
	const lambda = 0.94
	var variance float64
	first := true
	for i := 1; i < len(closes); i++ {
		if closes[i-1] == 0 {
			out[i] = math.Sqrt(variance)
			continue
		}
		r := (closes[i] - closes[i-1]) / closes[i-1]
		if first {
			variance = r * r
			first = false
		} else {
			variance = lambda*variance + (1-lambda)*r*r
		}
		out[i] = math.Sqrt(variance)
	}
	return out
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// calibrateVol fits scalar multipliers (betaAbs, betaRange) mapping the EWMA
// sigma forecast to the expected next-bar absolute return and high-low range.
// Only pairs fully observable at the end of ks are used (causal).
func calibrateVol(ks []exchange.Kline, closes, sigma []float64, window int) (betaAbs, betaRange float64) {
	betaAbs = 0.8 // normal E|r| / sigma = sqrt(2/pi)
	betaRange = 1.6
	if window <= 0 {
		window = 200
	}
	if len(closes) < 5 || len(ks) != len(closes) {
		return betaAbs, betaRange
	}
	start := 2
	if len(closes)-window > start {
		start = len(closes) - window
	}
	var numA, denA, numR, denR float64
	n := 0
	for i := start; i < len(closes); i++ {
		s := sigma[i-1]
		if s <= 0 || closes[i-1] <= 0 {
			continue
		}
		absRet := math.Abs(closes[i]/closes[i-1] - 1)
		rangeFrac := (ks[i].High - ks[i].Low) / closes[i-1]
		if rangeFrac < absRet {
			rangeFrac = absRet
		}
		numA += s * absRet
		denA += s * s
		numR += s * rangeFrac
		denR += s * s
		n++
	}
	if n < 20 || denA <= 0 {
		return betaAbs, betaRange
	}
	betaAbs = clamp(numA/denA, 0.3, 2.0)
	if denR > 0 {
		betaRange = clamp(numR/denR, 0.5, 5.0)
	}
	return betaAbs, betaRange
}

// VolMetrics holds historical causal calibration metrics for the volatility
// forecasts (predicting bar i from data up to bar i-1).
type VolMetrics struct {
	N                int     `json:"n"`
	AbsPredMeanPct   float64 `json:"absPredMeanPct"`
	AbsRealMeanPct   float64 `json:"absRealMeanPct"`
	AbsMaePct        float64 `json:"absMaePct"`
	AbsCorr          float64 `json:"absCorr"`
	RangePredMeanPct float64 `json:"rangePredMeanPct"`
	RangeRealMeanPct float64 `json:"rangeRealMeanPct"`
	RangeMaePct      float64 `json:"rangeMaePct"`
	RangeCorr        float64 `json:"rangeCorr"`
	EwmaSigmaAbsCorr float64 `json:"ewmaSigmaAbsCorr"`
	EwmaSigmaMaePct  float64 `json:"ewmaSigmaMaePct"`
}

// EvaluateVolatility runs a causal historical evaluation of the calibrated
// next-bar absolute-move and range forecasts (and uncalibrated EWMA sigma
// against absolute returns for comparison).
func EvaluateVolatility(ks []exchange.Kline, calWindow int) VolMetrics {
	if calWindow <= 0 {
		calWindow = 200
	}
	var m VolMetrics
	if len(ks) < calWindow+60 {
		return m
	}
	closes := make([]float64, len(ks))
	for i, k := range ks {
		closes[i] = k.Close
	}
	sigma := ewmaVolSeries(closes)
	var absP, absR, rngP, rngR, sig []float64
	start := calWindow + 20
	for i := start; i < len(ks); i++ {
		if closes[i-1] <= 0 || sigma[i-1] <= 0 {
			continue
		}
		bAbs, bRange := calibrateVol(ks[:i], closes[:i], sigma[:i], calWindow)
		ap := bAbs * sigma[i-1] * 100
		rp := bRange * sigma[i-1] * 100
		ar := math.Abs(closes[i]/closes[i-1]-1) * 100
		rr := (ks[i].High - ks[i].Low) / closes[i-1] * 100
		if rr < ar {
			rr = ar
		}
		absP = append(absP, ap)
		absR = append(absR, ar)
		rngP = append(rngP, rp)
		rngR = append(rngR, rr)
		sig = append(sig, sigma[i-1]*100)
	}
	m.N = len(absP)
	if m.N == 0 {
		return m
	}
	m.AbsPredMeanPct = mean(absP)
	m.AbsRealMeanPct = mean(absR)
	m.AbsMaePct = mae(absP, absR)
	m.AbsCorr = pearson(absP, absR)
	m.RangePredMeanPct = mean(rngP)
	m.RangeRealMeanPct = mean(rngR)
	m.RangeMaePct = mae(rngP, rngR)
	m.RangeCorr = pearson(rngP, rngR)
	m.EwmaSigmaAbsCorr = pearson(sig, absR)
	m.EwmaSigmaMaePct = mae(sig, absR)
	return m
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func mae(pred, real []float64) float64 {
	if len(pred) == 0 || len(pred) != len(real) {
		return 0
	}
	var s float64
	for i := range pred {
		s += math.Abs(pred[i] - real[i])
	}
	return s / float64(len(pred))
}

func pearson(a, b []float64) float64 {
	n := len(a)
	if n == 0 || n != len(b) {
		return 0
	}
	ma, mb := mean(a), mean(b)
	var cov, va, vb float64
	for i := 0; i < n; i++ {
		da, db := a[i]-ma, b[i]-mb
		cov += da * db
		va += da * da
		vb += db * db
	}
	if va <= 0 || vb <= 0 {
		return 0
	}
	return cov / math.Sqrt(va*vb)
}
