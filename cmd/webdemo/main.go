package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"

	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/web"
)

// webdemo runs the control plane against a mock exchange (no network), used by
// the Playwright end-to-end tests.
func main() {
	addr := flag.String("addr", ":18080", "listen address")
	flag.Parse()

	mock := exchange.NewMockClient()
	mock.SetTicker("ETHUSDT", 2000)

	strategies := exec.Strategies()
	mgr := manager.New(100000, 100,
		func(symbol string) strategy.Broker {
			b := exec.NewExchangeBroker(mock, symbol)
			b.SetFeeRate(0.001)
			return b
		},
		func(symbol string) core.MarketFunc { return exec.TickerMarket(mock, symbol) },
		func(name string, broker strategy.Broker) (strategy.Strategy, error) {
			newFn, ok := strategies[name]
			if !ok {
				return nil, fmt.Errorf("unknown strategy %q", name)
			}
			return newFn(broker), nil
		},
	)

	bus := events.NewBus(100)
	apiSrv := api.New(mgr, exec.SymbolPrice(mock))
	apiSrv.SetBus(bus)
	apiSrv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	apiSrv.SetKlines(mock.GetKlines)

	webSrv := web.New(mgr, bus)
	webSrv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	webSrv.SetStats(func(ctx context.Context, symbol string) (market.Stats, error) {
		ks, err := mock.GetKlines(ctx, symbol, "1h", 200)
		if err != nil {
			return market.Stats{}, err
		}
		st := market.Summarize(symbol, ks)
		if bid, ask, err := mock.GetBestBidAsk(ctx, symbol); err == nil {
			st.SpreadPct = market.SpreadPct(bid, ask)
		}
		return st, nil
	})
	webSrv.SetBacktest(func(ctx context.Context, p web.BacktestParams) (backtest.Result, error) {
		ks, err := mock.GetKlines(ctx, p.Symbol, p.Interval, p.Limit)
		if err != nil {
			return backtest.Result{}, err
		}
		closes := make([]float64, len(ks))
		for i, k := range ks {
			closes[i] = k.Close
		}
		return backtest.Run(closes, backtest.Config{
			PriceRange: p.PriceRange, GridSize: p.GridSize,
			TradeAmount: p.TradeAmount, FeeRate: p.Fee,
		}), nil
	})

	root := http.NewServeMux()
	apiSrv.Register(root)
	webSrv.Register(root)

	fmt.Printf("webdemo listening on %s\n", *addr)
	if err := http.ListenAndServe(*addr, root); err != nil {
		fmt.Printf("webdemo error: %v\n", err)
	}
}
