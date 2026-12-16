package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/kline"
)

func main() {
	endpoint := flag.String("endpoint", "https://api.binance.com", "public kline endpoint")
	symbolsFlag := flag.String("symbols", "ETHUSDT,BTCUSDT", "comma-separated symbols")
	interval := flag.String("interval", "1h", "kline interval")
	limit := flag.Int("limit", 6000, "bars per symbol")
	fee := flag.Float64("fee", 0.001, "per-side fee fraction")
	gridSize := flag.Int("grid", 20, "grid steps")
	window := flag.Int("window", 200, "grid evaluation window bars")
	contextBars := flag.Int("context", 200, "causal context bars before each window")
	bq := flag.Float64("bq", 1000, "quote budget")
	bb := flag.Float64("bb", 0.5, "base budget")
	amount := flag.Float64("amount", 0.01, "max base qty per order")
	train := flag.Int("train", 1500, "directional in-sample bars")
	test := flag.Int("test", 750, "directional out-of-sample bars")
	lookbacks := flag.String("lookbacks", "6,12,24,48,72,168", "directional lookbacks")
	verbose := flag.Bool("v", false, "print per-fold directional details")
	flag.Parse()

	fmt.Printf("Forecast research (causal): interval=%s bars=%d fee=%.4f grid=%d window=%d ctx=%d\n",
		*interval, *limit, *fee, *gridSize, *window, *contextBars)

	for _, sym := range strings.Split(*symbolsFlag, ",") {
		sym = strings.TrimSpace(sym)
		if sym == "" {
			continue
		}
		ks, err := kline.Fetch(*endpoint, sym, *interval, *limit)
		if err != nil {
			fmt.Printf("\n%s: fetch error: %v\n", sym, err)
			continue
		}
		if len(ks) < 2 {
			fmt.Printf("\n%s: not enough bars (%d)\n", sym, len(ks))
			continue
		}
		first, last := ks[0].Close, ks[len(ks)-1].Close
		fmt.Printf("\n=== %s: %d bars  %.4f -> %.4f (%+.2f%%) ===\n", sym, len(ks), first, last, (last-first)/first*100)

		gr := forecast.EvaluateGridFilter(ks, forecast.GridResearchConfig{
			Window: *window, Context: *contextBars, GridSize: *gridSize,
			BudgetQuote: *bq, BudgetBase: *bb, MaxAmount: *amount, FeeRate: *fee,
		})
		fmt.Printf("Grid regime filter: windows=%d (grid=%d, budget=%.0f quote + %.3f base)\n",
			gr.Always.Windows, *gridSize, *bq, *bb)
		fmt.Printf("%-10s %7s %6s %6s %11s %11s %11s %6s %8s\n",
			"method", "traded", "skips", "wins", "profit", "hold", "alpha", "fills", "maxDD%")
		for _, row := range []struct {
			name string
			r    forecast.GridBacktestResult
		}{{"always", gr.Always}, {"filtered", gr.Filtered}} {
			fmt.Printf("%-10s %7d %6d %6d %+11.4f %+11.4f %+11.4f %6d %8.2f\n",
				row.name, row.r.Traded, row.r.Skips, row.r.Wins, row.r.Profit, row.r.HoldProfit, row.r.Alpha, row.r.Fills, row.r.MaxDrawdownPct)
		}

		dr := forecast.EvaluateDirection(ks, forecast.DirectionConfig{
			Train: *train, Test: *test, Lookbacks: forecast.ParseLookbacks(*lookbacks), FeeRate: *fee,
		})
		vm := forecast.EvaluateVolatility(ks, 200)
		fmt.Printf("Vol calibration (causal next-bar): n=%d\n", vm.N)
		fmt.Printf("  abs:   pred=%.3f%% real=%.3f%% MAE=%.3fpp corr=%.3f\n",
			vm.AbsPredMeanPct, vm.AbsRealMeanPct, vm.AbsMaePct, vm.AbsCorr)
		fmt.Printf("  range: pred=%.3f%% real=%.3f%% MAE=%.3fpp corr=%.3f\n",
			vm.RangePredMeanPct, vm.RangeRealMeanPct, vm.RangeMaePct, vm.RangeCorr)
		fmt.Printf("  uncal EWMA sigma vs abs: corr=%.3f MAE=%.3fpp\n", vm.EwmaSigmaAbsCorr, vm.EwmaSigmaMaePct)
		fmt.Printf("Directional walk-forward (long/flat momentum+reversion; train=%d test=%d):\n", *train, *test)
		if len(dr.Folds) == 0 {
			fmt.Println("  not enough bars for a fold")
			continue
		}
		if *verbose {
			for _, f := range dr.Folds {
				fmt.Printf("  fold %d [%d:%d] IS look=%d mode=%-9s IS=%+.2f%% -> OOS=%+.2f%% hold=%+.2f%% trades=%d\n",
					f.Fold, f.TestStart, f.TestEnd, f.Lookback, f.Mode, f.ISReturnPct, f.OOSReturnPct, f.BuyHoldPct, f.OOSTrades)
			}
		}
		fmt.Printf("  folds=%d winFolds=%d OOS_compound=%+.2f%% buyHold_compound=%+.2f%% alpha=%+.2f%%\n",
			len(dr.Folds), dr.WinFolds, dr.OOSCompoundPct, dr.BuyHoldCompoundPct, dr.OOSAlphaPct)
	}
	if _, err := os.Stdout.WriteString(""); err != nil {
		os.Exit(1)
	}
}
