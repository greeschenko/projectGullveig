package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/kline"
	"greeschenko/projectGullveig/internal/pairs"
)

type pairData struct {
	label string
	a, b  []float64
}

func parsePairs(s string) [][2]string {
	var out [][2]string
	for _, item := range strings.Split(s, ",") {
		parts := strings.Split(strings.TrimSpace(item), ":")
		if len(parts) == 2 {
			out = append(out, [2]string{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])})
		}
	}
	return out
}

func parseFloats(s string) []float64 {
	var out []float64
	for _, x := range strings.Split(s, ",") {
		if v, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func main() {
	endpoint := flag.String("endpoint", "https://api.binance.com", "kline endpoint")
	pairsFlag := flag.String("pairs", "ETHUSDT:BTCUSDT,SOLUSDT:BTCUSDT,ETHUSDT:SOLUSDT", "A:B pairs")
	interval := flag.String("interval", "1h", "interval")
	limit := flag.Int("limit", 6000, "bars per symbol")
	train := flag.Int("train", 1500, "in-sample bars")
	test := flag.Int("test", 750, "out-of-sample bars")
	feesFlag := flag.String("fees", "0.0002,0.0004,0.0005", "fee per leg list")
	funding := flag.Float64("funding", 0.0, "funding drag per bar (fraction of equity while positioned)")
	verbose := flag.Bool("v", false, "print per-fold details")
	flag.Parse()

	pairList := parsePairs(*pairsFlag)
	fees := parseFloats(*feesFlag)

	klinesMap := map[string][]exchange.Kline{}
	for _, pr := range pairList {
		for _, sym := range pr {
			if _, ok := klinesMap[sym]; ok {
				continue
			}
			ks, err := kline.Fetch(*endpoint, sym, *interval, *limit)
			if err != nil {
				fmt.Printf("fetch %s: %v\n", sym, err)
				os.Exit(1)
			}
			klinesMap[sym] = ks
		}
	}

	var data []pairData
	for _, pr := range pairList {
		pa, pb := kline.Align(klinesMap[pr[0]], klinesMap[pr[1]])
		data = append(data, pairData{label: pr[0] + "/" + pr[1], a: pa, b: pb})
	}

	lookbacks := []int{50, 75, 100, 125, 150}
	entries := []float64{1.5, 2.0, 2.5}

	fmt.Printf("Pairs walk-forward: train=%d test=%d funding=%.6f/bar\n", *train, *test, *funding)
	fmt.Printf("%-18s %8s %6s %6s %10s %10s %9s\n", "pair", "fee", "folds", "win", "avgRet%", "compound%", "avgSharpe")

	feeComp := map[float64][]float64{}
	feeWins := map[float64]int{}
	feeFolds := map[float64]int{}
	feeTrades := map[float64]int{}

	for _, d := range data {
		n := len(d.a)
		if n < *train+*test {
			fmt.Printf("%-18s skip: only %d bars\n", d.label, n)
			continue
		}
		for _, fee := range fees {
			folds, winFolds := 0, 0
			sumOOS := 0.0
			compound := 1.0
			sharpeSum := 0.0
			for start := 0; start+*train+*test <= n; start += *test {
				folds++
				best := pairs.Params{Lookback: 100, EntryZ: 2, ExitZ: 0.3, StopZ: 4, FeeRate: fee, Capital: 1000, PeriodsPerYear: 8760, FundingRatePerBar: *funding}
				bestRet := math.Inf(-1)
				bestTrades := 0
				for _, lb := range lookbacks {
					for _, ez := range entries {
						p := pairs.Params{Lookback: lb, EntryZ: ez, ExitZ: 0.3, StopZ: 4, FeeRate: fee, Capital: 1000, PeriodsPerYear: 8760, FundingRatePerBar: *funding}
						r := pairs.Run(d.a[start:start+*train], d.b[start:start+*train], p)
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
				ts := start + *train
				te := ts + *test
				ws := ts - best.Lookback
				if ws < 0 {
					ws = 0
				}
				oos := pairs.Run(d.a[ws:te], d.b[ws:te], best)
				sumOOS += oos.ReturnPct
				compound *= 1 + oos.ReturnPct/100
				sharpeSum += oos.Sharpe
				feeTrades[fee] += oos.Trades
				if oos.ReturnPct > 0 {
					winFolds++
				}
				if *verbose {
					fmt.Printf("  fold %d %s fee=%.4f IS look=%d entry=%.1f ret=%.2f%% (%d tr) -> OOS %+.2f%% sharpe=%.2f dd=%.1f%% trades=%d\n",
						folds-1, d.label, fee, best.Lookback, best.EntryZ, bestRet, bestTrades, oos.ReturnPct, oos.Sharpe, oos.MaxDrawdownPct, oos.Trades)
				}
			}
			if folds == 0 {
				continue
			}
			avg := sumOOS / float64(folds)
			comp := (compound - 1) * 100
			fmt.Printf("%-18s %8.4f %6d %6d %10.2f %10.2f %9.2f\n", d.label, fee, folds, winFolds, avg, comp, sharpeSum/float64(folds))
			feeComp[fee] = append(feeComp[fee], comp)
			feeWins[fee] += winFolds
			feeFolds[fee] += folds
		}
	}

	fmt.Println("\n=== SUMMARY by fee (causal walk-forward, IS-opt -> OOS) ===")
	for _, fee := range fees {
		comps := feeComp[fee]
		if len(comps) == 0 {
			continue
		}
		sum := 0.0
		pos := 0
		for _, c := range comps {
			sum += c
			if c > 0 {
				pos++
			}
		}
		fmt.Printf("fee=%.4f  winFolds=%d/%d  pairsPositive=%d/%d  avgCompound=%.2f%%  oosTrades=%d\n",
			fee, feeWins[fee], feeFolds[fee], pos, len(comps), sum/float64(len(comps)), feeTrades[fee])
	}
}
