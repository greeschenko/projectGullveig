package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/order"
	"greeschenko/projectGullveig/internal/trader"
	"greeschenko/projectGullveig/internal/utils"
)

func main() {
	var initialCapital float64
	var initialPrice float64
	// Init logger
	log := logger.NewLogger()

	// Load config
	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		log.Error("Failed to load config: ", err)
		return
	}

	// Init Binance client
	client, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Error("Failed to init Binance client: ", err)
		return
	}

	// Setup context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	baseAsset, quoteAsset := utils.ParsePair(cfg.Trading.Pair)

	baseBal, err := client.GetBalance(ctx, baseAsset)
	if err != nil {
		log.Error("Failed to get base asset balance", "asset", baseAsset, "error", err)
		return
	}

	quoteBal, err := client.GetBalance(ctx, quoteAsset)
	if err != nil {
		log.Error("Failed to get quote asset balance", "asset", quoteAsset, "error", err)
		return
	}

	tickerData, err := client.GetTicker(ctx, cfg.Trading.Pair)
	if err != nil {
		log.Error("Failed to get ticker price", "symbol", cfg.Trading.Pair, "error", err)
		return
	}

	initialPrice = tickerData.Price
	initialCapital = (baseBal.Free+baseBal.Locked)*tickerData.Price + quoteBal.Free + quoteBal.Locked

	log.Info("🚀 Initial capital calculated",
		"base", baseAsset, "quote", quoteAsset,
		"price", tickerData.Price,
		"initialCapital", fmt.Sprintf("%.2f", initialCapital))

	// Init Order Manager
	orderManager := order.NewManager(client, log)

	// Init Grid Trader
	gridTrader := trader.NewGridTrader(client, log, cfg, orderManager)

	// Handle interrupt signal
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		fmt.Println("\n🔻 Stopping bot gracefully...")
        orderManager.CancelAllOpenOrders(ctx)
		cancel()
	}()

	// Start trading logic (placing grid orders)
	go gridTrader.Start(ctx)

	// Periodically sync order statuses
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("Context cancelled, shutting down...")
			fmt.Println("✅ Bot stopped.")
			return
		case <-ticker.C:
			// Sync order statuses
			if err := orderManager.SyncOrderStatuses(ctx); err != nil {
				log.Error("Failed to sync order statuses: ", err)
			}

			baseAsset, quoteAsset := utils.ParsePair(cfg.Trading.Pair)

			baseBal, err := client.GetBalance(ctx, baseAsset)
			if err != nil {
				log.Error("Failed to get base asset balance", "asset", baseAsset, "error", err)
			}

			quoteBal, err := client.GetBalance(ctx, quoteAsset)
			if err != nil {
				log.Error("Failed to get quote asset balance", "asset", quoteAsset, "error", err)
			}

			ticker, err := client.GetTicker(ctx, cfg.Trading.Pair)
			if err != nil {
				log.Warn("⚠️ Failed to fetch ticker price", "symbol", cfg.Trading.Pair, "error", err)
			} else {
				netWorth := (baseBal.Free+baseBal.Locked)*ticker.Price + quoteBal.Free + quoteBal.Locked
				profit := netWorth - initialCapital

				log.Info("💰 Current balance",
					"asset", baseAsset, "free", baseBal.Free, "locked", baseBal.Locked,
					"asset", quoteAsset, "free", quoteBal.Free, "locked", quoteBal.Locked,
					"price", ticker.Price)
				log.Info("📊 Profit summary",
					"netWorth", fmt.Sprintf("%.2f", netWorth),
					"initial", fmt.Sprintf("%.2f", initialCapital),
					"profit", fmt.Sprintf("%.2f", profit))
				log.Info("📊 Price change",
					"init", fmt.Sprintf("%.2f", initialPrice),
					"current", fmt.Sprintf("%.2f", ticker.Price),
					"delta", fmt.Sprintf("%.2f", initialPrice-ticker.Price))
			}
			if gridTrader.ShouldShiftGrid(ticker.Price, initialPrice) {
				gridTrader.ShiftGrid(ctx, ticker.Price)
				initialPrice = ticker.Price
			}
		}
	}
}
