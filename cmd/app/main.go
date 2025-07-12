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
	var maxProfit float64 = 0
	var shiftCount int = 0
	const maxAllowedShifts = 3 // можна винести в config.yaml

	log := logger.NewLogger()

	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		log.Error("Failed to load config: ", err)
		return
	}

	client, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Error("Failed to init Binance client: ", err)
		return
	}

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

	orderManager := order.NewManager(client, log)
	gridTrader := trader.NewGridTrader(client, log, cfg, orderManager)

	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		fmt.Println("\n🔻 Stopping bot gracefully...")
		orderManager.CancelAllOpenOrders(ctx)
		cancel()
	}()

	go gridTrader.Start(ctx)

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("Context cancelled, shutting down...")
			fmt.Println("✅ Bot stopped.")
			return
		case <-ticker.C:
			if err := orderManager.SyncOrderStatuses(ctx); err != nil {
				log.Error("Failed to sync order statuses: ", err)
			}

			baseBal, err := client.GetBalance(ctx, baseAsset)
			if err != nil {
				log.Error("Failed to get base asset balance", "asset", baseAsset, "error", err)
			}

			quoteBal, err := client.GetBalance(ctx, quoteAsset)
			if err != nil {
				log.Error("Failed to get quote asset balance", "asset", quoteAsset, "error", err)
			}

			tickerData, err := client.GetTicker(ctx, cfg.Trading.Pair)
			if err != nil {
				log.Warn("⚠️ Failed to fetch ticker price", "symbol", cfg.Trading.Pair, "error", err)
				continue
			}

			netWorth := (baseBal.Free+baseBal.Locked)*tickerData.Price + quoteBal.Free + quoteBal.Locked
			profit := netWorth - initialCapital

			if profit > maxProfit {
				maxProfit = profit
			}

			log.Info("💰 Current balance",
				"asset", baseAsset, "free", baseBal.Free, "locked", baseBal.Locked,
				"asset", quoteAsset, "free", quoteBal.Free, "locked", quoteBal.Locked,
				"price", tickerData.Price)

			log.Info("📊 Profit summary",
				"netWorth", fmt.Sprintf("%.2f", netWorth),
				"initial", fmt.Sprintf("%.2f", initialCapital),
				"profit", fmt.Sprintf("%.2f", profit),
				"maxProfit", fmt.Sprintf("%.2f", maxProfit))

			log.Info("📊 Price change",
				"init", fmt.Sprintf("%.2f", initialPrice),
				"current", fmt.Sprintf("%.2f", tickerData.Price),
				"delta", fmt.Sprintf("%.2f", tickerData.Price-initialPrice))

			// 💥 Adaptive stop logic
			if cfg.Trading.MaxLoss > 0 && maxProfit-profit > cfg.Trading.MaxLoss {
				if shiftCount < maxAllowedShifts {
					shiftCount++
					log.Warn("⚠️ Max loss exceeded. Shifting grid instead of stopping.",
						"drawdown", fmt.Sprintf("%.2f", maxProfit-profit),
						"allowed", fmt.Sprintf("%.2f", cfg.Trading.MaxLoss),
						"shifts", shiftCount,
						"limit", maxAllowedShifts)

					gridTrader.ShiftGrid(ctx, tickerData.Price)
					initialPrice = tickerData.Price
					maxProfit = profit // reset maxProfit after adjustment
				} else {
					log.Error("❌ Max allowed grid shifts reached. Stopping bot.",
						"drawdown", fmt.Sprintf("%.2f", maxProfit-profit),
						"shifts", shiftCount)
					orderManager.CancelAllOpenOrders(ctx)
					cancel()
					continue
				}
			}

			// Regular grid shifting
			if gridTrader.ShouldShiftGrid(tickerData.Price, initialPrice) {
				gridTrader.ShiftGrid(ctx, tickerData.Price)
				initialPrice = tickerData.Price
			}
		}
	}
}
