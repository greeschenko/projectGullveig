package main

import (
	"flag"
	"fmt"
	"os"

	"greeschenko/projectGullveig/internal/backtest"
)

func main() {
	var (
		rangeFlag  = flag.Float64("range", 600, "total grid width (price range)")
		sizeFlag   = flag.Int("size", 30, "number of grid steps")
		amountFlag = flag.Float64("amount", 0.02, "base-asset quantity per order")
		feeFlag    = flag.Float64("fee", 0.001, "fee per side (0.001 = 0.1%)")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [flags] <prices-file>\n\n", os.Args[0])
		fmt.Fprintln(os.Stderr, "Prices file: one price per line, or CSV with price in the first column.")
		flag.PrintDefaults()
	}
	flag.Parse()

	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(1)
	}

	f, err := os.Open(flag.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot open prices file: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	prices, err := backtest.LoadPrices(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot parse prices: %v\n", err)
		os.Exit(1)
	}

	res := backtest.Run(prices, backtest.Config{
		PriceRange:  *rangeFlag,
		GridSize:    *sizeFlag,
		TradeAmount: *amountFlag,
		FeeRate:     *feeFlag,
	})

	fmt.Printf("Backtest over %d prices\n", len(prices))
	fmt.Printf("  Round trips:     %d\n", res.RoundTrips)
	fmt.Printf("  Wins:            %d\n", res.Wins)
	fmt.Printf("  Win rate:        %.2f%%\n", res.WinRate)
	fmt.Printf("  Realized PnL:    %.2f\n", res.RealizedPnL)
	fmt.Printf("  Avg per trip:    %.2f\n", res.AvgPerTrip)
	fmt.Printf("  Max drawdown:    %.2f\n", res.MaxDrawdown)
	fmt.Printf("  Final equity:    %.2f\n", res.FinalEquity)
}
