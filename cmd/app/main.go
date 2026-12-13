package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/persist"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/utils"
)

// cmd/app is a thin single-bot CLI over the same engine as gullveigd.
func main() {
	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		os.Stderr.WriteString("Failed to load config: " + err.Error() + "\n")
		os.Exit(1)
	}

	log := logger.NewLogger(cfg.LogFile, cfg.LogFormat)

	client, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Error("Failed to init Binance client", "error", err)
		return
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	baseAsset, quoteAsset := utils.ParsePair(cfg.Trading.Pair)
	acc, err := client.GetAccount(ctx)
	if err != nil {
		log.Error("Failed to fetch account", "error", err)
		return
	}
	var quoteFree, baseFree float64
	if b := acc[quoteAsset]; b != nil {
		quoteFree = b.Free
	}
	if b := acc[baseAsset]; b != nil {
		baseFree = b.Free
	}

	strategies := exec.Strategies()
	mgr := manager.New(quoteFree, baseFree,
		func(symbol string) strategy.Broker {
			b := exec.NewExchangeBroker(client, symbol)
			b.SetFeeRate(cfg.FeeRate())
			return b
		},
		func(symbol string) core.MarketFunc { return exec.TickerMarket(client, symbol) },
		func(name string, broker strategy.Broker) (strategy.Strategy, error) {
			newFn, ok := strategies[name]
			if !ok {
				return nil, fmt.Errorf("unknown strategy %q", name)
			}
			return newFn(broker), nil
		},
	)
	mgr.SetRootContext(ctx)
	mgr.SetMode(cfg.Mode)
	maxBots, maxPerBot, maxPct, maxPair, maxDD := cfg.RiskSettings()
	mgr.SetLimits(manager.RiskLimits{
		MaxBots: maxBots, MaxPerBotBudget: maxPerBot, MaxTotalBudgetPct: maxPct,
		MaxPairExposure: maxPair, GlobalMaxDrawdownPct: maxDD,
	})

	var st *store.Store
	if opened, err := store.Open(cfg.DBFile()); err != nil {
		log.Warn("Could not open state DB; running without persistence", "error", err)
	} else {
		st = opened
		defer st.Close()
		mgr.SetPersistence(persist.New(st))
	}

	tk, err := client.GetTicker(ctx, cfg.Trading.Pair)
	if err != nil {
		log.Error("Failed to get ticker", "error", err)
		return
	}

	params := map[string]any{
		"priceRange":  cfg.Trading.PriceRange,
		"gridSize":    cfg.Trading.GridSize,
		"tradeAmount": cfg.Trading.TradeAmount,
	}
	id, err := mgr.Start(ctx, manager.StartRequest{
		Symbol:      cfg.Trading.Pair,
		Strategy:    "grid",
		Params:      params,
		BudgetQuote: quoteFree,
		BudgetBase:  baseFree,
		Interval:    cfg.Tick(),
		StartPrice:  tk.Price,
	})
	if err != nil {
		log.Error("Failed to start bot", "error", err)
		return
	}
	log.Info("Bot started", "id", id, "symbol", cfg.Trading.Pair, "price", tk.Price)

	go mgr.RunSync(ctx, 5*time.Second)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	log.Info("Stopping bot")
	stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.StopAll(shutdownCtx); err != nil {
		log.Warn("Error stopping bot", "error", err)
	}
	log.Sync()
	log.Close()
}
