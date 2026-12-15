package pairs

import "math"

// Params controls a pairs/stat-arb backtest.
type Params struct {
	Lookback          int     // bars used to estimate hedge ratio and z-score
	EntryZ            float64 // open when |z| >= EntryZ
	ExitZ             float64 // close when |z| <= ExitZ
	StopZ             float64 // close on |z| >= StopZ (divergence)
	FeeRate           float64 // per-side fee fraction (charged on entry and exit, both legs)
	Capital           float64
	PeriodsPerYear    float64
	FundingRatePerBar float64 // optional per-bar funding drag as fraction of equity while positioned
}

// Result is the outcome of a pairs backtest.
type Result struct {
	ReturnPct      float64
	Sharpe         float64
	MaxDrawdownPct float64
	Trades         int
	Wins           int
	WinRate        float64
	Fees           float64
	Equity         []float64
}

func ols(x, y []float64) (alpha, beta float64) {
	n := float64(len(x))
	if n == 0 {
		return 0, 0
	}
	var mx, my float64
	for i := range x {
		mx += x[i]
		my += y[i]
	}
	mx /= n
	my /= n
	var cov, variance float64
	for i := range x {
		dx := x[i] - mx
		cov += dx * (y[i] - my)
		variance += dx * dx
	}
	if variance == 0 {
		return my, 0
	}
	beta = cov / variance
	alpha = my - beta*mx
	return alpha, beta
}

func meanStd(v []float64) (float64, float64) {
	n := float64(len(v))
	if n == 0 {
		return 0, 0
	}
	var sum float64
	for _, x := range v {
		sum += x
	}
	m := sum / n
	var vv float64
	for _, x := range v {
		d := x - m
		vv += d * d
	}
	return m, math.Sqrt(vv / n)
}

// Signal computes the current spread z-score and hedge ratio using only the
// prior Lookback bars plus the latest price (causal).
func Signal(priceA, priceB []float64, p Params) (z, beta float64, ok bool) {
	n := len(priceA)
	if n != len(priceB) || p.Lookback < 2 || n < p.Lookback+1 {
		return 0, 0, false
	}
	logA := make([]float64, n)
	logB := make([]float64, n)
	for i := 0; i < n; i++ {
		if priceA[i] <= 0 || priceB[i] <= 0 {
			return 0, 0, false
		}
		logA[i] = math.Log(priceA[i])
		logB[i] = math.Log(priceB[i])
	}
	winA := logA[n-p.Lookback-1 : n-1]
	winB := logB[n-p.Lookback-1 : n-1]
	alpha, beta := ols(winB, winA)
	resid := make([]float64, len(winA))
	for j := range winA {
		resid[j] = winA[j] - (alpha + beta*winB[j])
	}
	m, sd := meanStd(resid)
	e := logA[n-1] - (alpha + beta*logB[n-1])
	if sd > 0 {
		z = (e - m) / sd
	}
	return z, beta, true
}

// Run backtests a causal pairs strategy over aligned price series.
// When pos=+1 it is long A / short B (beta-hedged); pos=-1 is the reverse.
// Returns are measured on log prices (beta is a log-log elasticity).
func Run(priceA, priceB []float64, p Params) Result {
	var res Result
	n := len(priceA)
	if n != len(priceB) || p.Lookback <= 1 || n <= p.Lookback+1 || p.Capital <= 0 {
		return res
	}
	if p.PeriodsPerYear <= 0 {
		p.PeriodsPerYear = 24 * 365
	}

	logA := make([]float64, n)
	logB := make([]float64, n)
	for i := 0; i < n; i++ {
		logA[i] = math.Log(priceA[i])
		logB[i] = math.Log(priceB[i])
	}

	equity := p.Capital
	pos := 0
	var entryEquity float64
	var rets []float64
	res.Equity = make([]float64, 0, n)
	peak := equity
	maxDD := 0.0

	for i := p.Lookback; i < n; i++ {
		winA := logA[i-p.Lookback : i]
		winB := logB[i-p.Lookback : i]
		alpha, beta := ols(winB, winA)

		resid := make([]float64, len(winA))
		for j := range winA {
			resid[j] = winA[j] - (alpha + beta*winB[j])
		}
		m, sd := meanStd(resid)
		e := logA[i] - (alpha + beta*logB[i])
		z := 0.0
		if sd > 0 {
			z = (e - m) / sd
		}

		// mark-to-market for existing position
		if pos != 0 {
			ra := logA[i] - logA[i-1]
			rb := logB[i] - logB[i-1]
			pnl := equity * float64(pos) * (ra - beta*rb)
			equity += pnl
			if p.FundingRatePerBar > 0 {
				equity -= equity * p.FundingRatePerBar
			}
		}

		// signals
		if pos == 0 {
			if z <= -p.EntryZ || z >= p.EntryZ {
				fee := equity * p.FeeRate * 2 // two legs
				equity -= fee
				res.Fees += fee
				if z >= p.EntryZ {
					pos = -1
				} else {
					pos = 1
				}
				entryEquity = equity
				res.Trades++
			}
		} else {
			closeIt := math.Abs(z) <= p.ExitZ || math.Abs(z) >= p.StopZ
			if closeIt {
				fee := equity * p.FeeRate * 2
				equity -= fee
				res.Fees += fee
				if equity > entryEquity {
					res.Wins++
				}
				pos = 0
			}
		}

		if len(rets) > 0 {
			prev := res.Equity[len(res.Equity)-1]
			if prev > 0 {
				rets = append(rets, (equity-prev)/prev)
			}
		} else if i == p.Lookback {
			// seed first return vs starting capital
			rets = append(rets, (equity-p.Capital)/p.Capital)
		}
		res.Equity = append(res.Equity, equity)
		if equity > peak {
			peak = equity
		}
		if peak > 0 {
			if dd := (peak - equity) / peak * 100; dd > maxDD {
				maxDD = dd
			}
		}
	}

	res.ReturnPct = (equity - p.Capital) / p.Capital * 100
	res.MaxDrawdownPct = maxDD
	if res.Trades > 0 {
		res.WinRate = float64(res.Wins) / float64(res.Trades) * 100
	}
	if len(rets) > 1 {
		var mean float64
		for _, r := range rets {
			mean += r
		}
		mean /= float64(len(rets))
		var vv float64
		for _, r := range rets {
			d := r - mean
			vv += d * d
		}
		variance := vv / float64(len(rets))
		if variance > 0 {
			res.Sharpe = mean / math.Sqrt(variance) * math.Sqrt(p.PeriodsPerYear)
		}
	}
	return res
}
