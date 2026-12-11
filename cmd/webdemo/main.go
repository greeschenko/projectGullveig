package main

import (
	"flag"
	"fmt"
	"net/http"

	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/manager"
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
		func(symbol string) strategy.Broker { return exec.NewExchangeBroker(mock, symbol) },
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

	root := http.NewServeMux()
	apiSrv.Register(root)
	webSrv.Register(root)

	fmt.Printf("webdemo listening on %s\n", *addr)
	if err := http.ListenAndServe(*addr, root); err != nil {
		fmt.Printf("webdemo error: %v\n", err)
	}
}
