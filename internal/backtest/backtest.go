package backtest

import (
	"sort"
)

// Config defines a grid backtest run.
type Config struct {
	PriceRange  float64 // total width of the grid
	GridSize    int     // number of steps
	TradeAmount float64 // base-asset quantity per order
	FeeRate     float64 // fraction charged per side (e.g. 0.001 = 0.1%)
}

// Result holds aggregate metrics of a backtest run.
type Result struct {
	RoundTrips  int     // completed buy->sell round trips
	Wins        int     // round trips with positive net profit
	WinRate     float64 // Wins / RoundTrips * 100
	RealizedPnL float64 // sum of round-trip profits (quote currency)
	AvgPerTrip  float64 // RealizedPnL / RoundTrips
	MaxDrawdown float64 // max peak-to-trough of the cumulative PnL curve
	FinalEquity float64 // cumulative PnL at the end (or final net worth for grid sim)
	// Extended metrics populated by RunGridResult (full strategy simulation).
	NetWorthEnd       float64
	Profit            float64
	Fees              float64
	MaxDrawdownPct    float64
	ProtectionShifts  int
	ProtectionPauses  int
	ProtectionResumes int
}

// Run simulates a static grid over the given price series (e.g. closes).
//
// Model: a grid of levels spaced by PriceRange/GridSize is centred on the first
// price. A "pair" is a buy at level i and a sell at level i+1. Pairs whose buy
// level is at or below the start price are considered already long (the bot
// holds base); others start armed. When price falls through a level the pair's
// buy fills; when it later rises through the next level the pair's sell fills,
// completing a round trip whose profit is step*qty minus fees.
func Run(prices []float64, cfg Config) Result {
	var res Result
	if len(prices) < 2 || cfg.GridSize <= 0 || cfg.PriceRange <= 0 || cfg.TradeAmount <= 0 {
		return res
	}

	step := cfg.PriceRange / float64(cfg.GridSize)
	if step <= 0 {
		return res
	}

	center := prices[0]
	half := cfg.GridSize / 2

	// levels[i] = center + (i-half)*step, for i in [0, GridSize].
	n := cfg.GridSize // last index
	levels := make([]float64, n+1)
	for i := 0; i <= n; i++ {
		levels[i] = center + float64(i-half)*step
	}

	// holding[i] => pair i currently holds a long opened at levels[i].
	holding := make([]bool, n)
	for i := 0; i < n; i++ {
		holding[i] = levels[i] <= center
	}

	cumulative := 0.0
	peak := 0.0

	complete := func(pair int) {
		buyLevel := levels[pair]
		sellLevel := levels[pair+1]
		qty := cfg.TradeAmount
		fees := cfg.FeeRate * qty * (buyLevel + sellLevel)
		profit := (sellLevel-buyLevel)*qty - fees

		res.RoundTrips++
		if profit > 0 {
			res.Wins++
		}
		res.RealizedPnL += profit
		cumulative += profit
		if cumulative > peak {
			peak = cumulative
		}
		if dd := peak - cumulative; dd > res.MaxDrawdown {
			res.MaxDrawdown = dd
		}
	}

	for k := 1; k < len(prices); k++ {
		prev, curr := prices[k-1], prices[k]
		if curr > prev {
			// Up move: sell orders at levels in (prev, curr].
			var crossed []int
			for i := 0; i <= n; i++ {
				if levels[i] > prev && levels[i] <= curr {
					crossed = append(crossed, i)
				}
			}
			sort.Ints(crossed) // lowest level first
			for _, i := range crossed {
				pair := i - 1
				if pair >= 0 && holding[pair] {
					holding[pair] = false
					complete(pair)
				}
			}
		} else if curr < prev {
			// Down move: buy orders at levels in [curr, prev).
			var crossed []int
			for i := 0; i <= n; i++ {
				if levels[i] >= curr && levels[i] < prev {
					crossed = append(crossed, i)
				}
			}
			sort.Sort(sort.Reverse(sort.IntSlice(crossed))) // highest level first
			for _, i := range crossed {
				if i <= n-1 && !holding[i] {
					holding[i] = true
				}
			}
		}
	}

	if res.RoundTrips > 0 {
		res.WinRate = float64(res.Wins) / float64(res.RoundTrips) * 100
		res.AvgPerTrip = res.RealizedPnL / float64(res.RoundTrips)
	}
	res.FinalEquity = cumulative
	return res
}
