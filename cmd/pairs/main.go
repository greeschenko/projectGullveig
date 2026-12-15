package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/futures"
	"greeschenko/projectGullveig/internal/pairs"
)

// dryBroker fetches real klines but simulates orders/positions in memory.
type dryBroker struct {
	klines *futures.BinanceBroker
	mock   *futures.MockBroker
}

func (d dryBroker) Klines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error) {
	return d.klines.Klines(ctx, symbol, interval, limit)
}
func (d dryBroker) PlaceMarket(ctx context.Context, symbol string, side exchange.OrderSide, qty float64, reduceOnly bool) (string, error) {
	return d.mock.PlaceMarket(ctx, symbol, side, qty, reduceOnly)
}
func (d dryBroker) Position(ctx context.Context, symbol string) (float64, error) {
	return d.mock.Position(ctx, symbol)
}

func main() {
	symA := flag.String("a", "ETHUSDT", "leg A symbol")
	symB := flag.String("b", "BTCUSDT", "leg B symbol")
	interval := flag.String("interval", "1h", "kline interval")
	lookback := flag.Int("lookback", 100, "z-score lookback bars")
	entryZ := flag.Float64("entryZ", 2.0, "entry z threshold")
	exitZ := flag.Float64("exitZ", 0.3, "exit z threshold")
	stopZ := flag.Float64("stopZ", 4.0, "stop z threshold")
	notional := flag.Float64("notional", 500, "USD notional of leg A")
	poll := flag.Duration("poll", 60*time.Second, "poll interval")
	steps := flag.Int("steps", 0, "number of steps (0 = run until signal)")
	dry := flag.Bool("dry-run", true, "simulate orders in memory (real klines)")
	paper := flag.Bool("paper", false, "paper-trading account with persistence (real klines)")
	statePath := flag.String("state", "paper_state.json", "paper account state file")
	feeRate := flag.Float64("fee", 0.0004, "paper per-side fee fraction (taker 0.0004 / maker 0.0002)")
	capital := flag.Float64("capital", 1000, "paper initial capital USDT")
	equityOut := flag.String("equity", "", "optional CSV path for equity snapshots")
	fapiKey := flag.String("key", "", "futures API key (live)")
	fapiSecret := flag.String("secret", "", "futures API secret (live)")
	fapiEndpoint := flag.String("fapi", "https://testnet.binancefuture.com", "futures API endpoint (live)")
	klineEndpoint := flag.String("klines", "https://fapi.binance.com", "public kline endpoint")
	flag.Parse()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		fmt.Println("stopping pairs runner...")
		stop()
	}()

	var broker futures.Broker
	var paperBroker *futures.PaperBroker
	switch {
	case *paper:
		src := futures.NewBinance("", "", *klineEndpoint)
		pb, err := futures.NewPaperBroker(src, *capital, *feeRate, *statePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "paper init:", err)
			os.Exit(1)
		}
		paperBroker = pb
		broker = pb
	case *dry:
		broker = dryBroker{
			klines: futures.NewBinance("", "", *klineEndpoint),
			mock:   futures.NewMockBroker(),
		}
	default:
		if *fapiKey == "" || *fapiSecret == "" {
			fmt.Fprintln(os.Stderr, "live mode requires -key and -secret")
			os.Exit(1)
		}
		broker = futures.NewBinance(*fapiKey, *fapiSecret, *fapiEndpoint)
	}

	cfg := pairs.LiveConfig{
		SymbolA: *symA, SymbolB: *symB, Interval: *interval,
		Params: pairs.Params{
			Lookback: *lookback, EntryZ: *entryZ, ExitZ: *exitZ, StopZ: *stopZ,
		},
		NotionalA: *notional,
	}
	r := pairs.NewRunner(broker, cfg)
	if err := r.Adopt(ctx); err != nil {
		fmt.Printf("adopt existing position: %v\n", err)
	}

	var eqFile *os.File
	if *equityOut != "" {
		f, err := os.OpenFile(*equityOut, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			fmt.Fprintln(os.Stderr, "equity file:", err)
			os.Exit(1)
		}
		defer f.Close()
		eqFile = f
		if st, _ := f.Stat(); st != nil && st.Size() == 0 {
			_, _ = f.WriteString("time,equity,realized,unrealized,fees,orders,trades,wins\n")
		}
	}

	fmt.Printf("Pairs runner %s (paper=%v dry-run=%v lookback=%d entryZ=%.1f fee=%.4f)\n",
		cfg.Label(), *paper, *dry, *lookback, *entryZ, *feeRate)

	done := 0
	for {
		if err := r.Step(ctx); err != nil {
			fmt.Printf("step error: %v\n", err)
		}
		if paperBroker != nil {
			s := paperBroker.Snapshot()
			fmt.Printf("[%s] equity=%.2f ret=%.2f%% realized=%.4f unreal=%.4f fees=%.4f orders=%d trades=%d wins=%d\n",
				time.Now().Format("15:04:05"), s.Equity, s.ReturnPct, s.Realized, s.Unrealized, s.Fees, s.Orders, s.Trades, s.Wins)
			if eqFile != nil {
				fmt.Fprintf(eqFile, "%s,%.4f,%.4f,%.4f,%.4f,%d,%d,%d\n",
					time.Now().UTC().Format(time.RFC3339), s.Equity, s.Realized, s.Unrealized, s.Fees, s.Orders, s.Trades, s.Wins)
			}
		} else {
			st := r.State()
			fmt.Printf("[%s] pos=%d z=%.2f beta=%.3f trades=%d realized=%.4f lastErr=%s\n",
				time.Now().Format("15:04:05"), st.Pos, st.Z, st.Beta, st.Trades, st.Realized, st.LastErr)
		}
		done++
		if *steps > 0 && done >= *steps {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(*poll):
		}
	}
}
