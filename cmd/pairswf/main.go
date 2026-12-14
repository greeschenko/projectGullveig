package main

import (
	"flag"
	"fmt"
	"math"
	"os"

	"greeschenko/projectGullveig/internal/kline"
	"greeschenko/projectGullveig/internal/pairs"
)

func main() {
	endpoint := flag.String("endpoint", "https://api.binance.com", "kline endpoint")
	symA := flag.String("a", "ETHUSDT", "leg A")
	symB := flag.String("b", "BTCUSDT", "leg B")
	interval := flag.String("interval", "1h", "interval")
	limit := flag.Int("limit", 6000, "bars")
	train := flag.Int("train", 2000, "in-sample bars")
	test := flag.Int("test", 1000, "out-of-sample bars")
	fee := flag.Float64("fee", 0.0002, "per-leg fee")
	flag.Parse()

	ka, err := kline.Fetch(*endpoint, *symA, *interval, *limit)
	if err != nil {
		fmt.Println("fetch A:", err)
		os.Exit(1)
	}
	kb, err := kline.Fetch(*endpoint, *symB, *interval, *limit)
	if err != nil {
		fmt.Println("fetch B:", err)
		os.Exit(1)
	}
	pa, pb := kline.Align(ka, kb)
	n := len(pa)
	fmt.Printf("Pairs walk-forward %s/%s: %d aligned bars, fee=%.4f/leg\n", *symA, *symB, n, *fee)
	if n < *train+*test {
		fmt.Printf("not enough bars (%d < %d)\n", n, *train+*test)
		return
	}

	lookbacks := []int{50, 75, 100, 125, 150}
	entries := []float64{1.5, 2.0, 2.5}

	folds := 0
	winFolds := 0
	sumOOS := 0.0
	compound := 1.0
	var shopes []float64

	for start := 0; start+*train+*test <= n; start += *test {
		folds++
		trA := pa[start : start+*train]
		trB := pb[start : start+*train]

		best := pairs.Params{Lookback: 100, EntryZ: 2, ExitZ: 0.3, StopZ: 4, FeeRate: *fee, Capital: 1000, PeriodsPerYear: 8760}
		bestRet := math.Inf(-1)
		bestTrades := 0
		for _, lb := range lookbacks {
			for _, ez := range entries {
				p := pairs.Params{Lookback: lb, EntryZ: ez, ExitZ: 0.3, StopZ: 4, FeeRate: *fee, Capital: 1000, PeriodsPerYear: 8760}
				r := pairs.Run(trA, trB, p)
				if r.Trades >= 5 && r.ReturnPct > bestRet {
					bestRet = r.ReturnPct
					best = p
					bestTrades = r.Trades
				}
			}
		}
		if math.IsInf(bestRet, -1) {
			continue
		}

		// Out-of-sample with causal warmup from the end of train.
		ts := start + *train
		te := ts + *test
		ws := ts - best.Lookback
		if ws < 0 {
			ws = 0
		}
		oos := pairs.Run(pa[ws:te], pb[ws:te], best)
		sumOOS += oos.ReturnPct
		compound *= 1 + oos.ReturnPct/100
		shopes = append(shopes, oos.Sharpe)
		if oos.ReturnPct > 0 {
			winFolds++
		}
		fmt.Printf("fold %d: IS look=%d entry=%.1f ret=%.2f%% (%d trades) -> OOS +%.2f%% sharpe=%.2f dd=%.1f%% trades=%d\n",
			folds-1, best.Lookback, best.EntryZ, bestRet, bestTrades, oos.ReturnPct, oos.Sharpe, oos.MaxDrawdownPct, oos.Trades)
	}

	if folds > 0 {
		avg := sumOOS / float64(folds)
		avgSharpe := 0.0
		for _, s := range shopes {
			avgSharpe += s
		}
		avgSharpe /= float64(len(shopes))
		fmt.Printf("\nAGGREGATE OOS: folds=%d winFolds=%d avgReturn=%.2f%% compound=%.2f%% avgSharpe=%.2f\n",
			folds, winFolds, avg, (compound-1)*100, avgSharpe)
	}
}
