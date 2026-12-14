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
	dry := flag.Bool("dry-run", true, "simulate orders (real klines) instead of trading")
	fapiKey := flag.String("key", "", "futures API key (live)")
	fapiSecret := flag.String("secret", "", "futures API secret (live)")
	fapiEndpoint := flag.String("fapi", "https://testnet.binancefuture.com", "futures API endpoint (live)")
	klineEndpoint := flag.String("klines", "https://fapi.binance.com", "public kline endpoint (dry-run)")
	flag.Parse()

	var broker futures.Broker
	if *dry {
		broker = dryBroker{
			klines: futures.NewBinance("", "", *klineEndpoint),
			mock:   futures.NewMockBroker(),
		}
	} else {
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

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		fmt.Println("stopping pairs runner...")
		stop()
	}()

	fmt.Printf("Pairs runner %s (dry-run=%v lookback=%d entryZ=%.1f exitZ=%.1f stopZ=%.1f notional=%.0f)\n",
		cfg.Label(), *dry, *lookback, *entryZ, *exitZ, *stopZ, *notional)

	done := 0
	for {
		if err := r.Step(ctx); err != nil {
			fmt.Printf("step error: %v\n", err)
		}
		st := r.State()
		fmt.Printf("[%s] pos=%d z=%.2f beta=%.3f trades=%d realized=%.4f\n",
			time.Now().Format("15:04:05"), st.Pos, st.Z, st.Beta, st.Trades, st.Realized)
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
