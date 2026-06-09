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
	"greeschenko/projectGullveig/internal/pnl"
	"greeschenko/projectGullveig/internal/risk"
	"greeschenko/projectGullveig/internal/trader"
	"greeschenko/projectGullveig/internal/utils"
)

func main() {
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

	streamer, err := exchange.NewBinanceStreamer(cfg)
	if err != nil {
		log.Error("Failed to init Binance streamer: ", err)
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

	lastGridCenter := tickerData.Price
	currentPrice := tickerData.Price

	initialPortfolio := pnl.Portfolio{
		BaseFree:    baseBal.Free,
		BaseLocked:  baseBal.Locked,
		QuoteFree:   quoteBal.Free,
		QuoteLocked: quoteBal.Locked,
		Price:       tickerData.Price,
	}
	initialCapital := pnl.CalculateNetWorth(initialPortfolio)

	log.Info("Initial capital calculated",
		"base", baseAsset, "quote", quoteAsset,
		"price", tickerData.Price,
		"initialCapital", fmt.Sprintf("%.2f", initialCapital))

	tradingCfg := cfg.Trading
	pauseDuration, err := time.ParseDuration(tradingCfg.PauseDuration)
	if err != nil {
		pauseDuration = 15 * time.Minute
	}

	orderStore, err := order.NewStoreWithPersistence("orders_state.json")
	if err != nil {
		log.Warn("Could not load persisted orders", "error", err)
	}
	orderManager := order.NewManagerWithStore(client, log, orderStore)
	orderManager.PurgeStaleOrders(ctx)

	gridTrader := trader.NewGridTrader(client, log, cfg, orderManager)

	checker := risk.NewChecker(
		tradingCfg.MaxLoss,
		tradingCfg.MaxShifts,
		tradingCfg.ShiftThresholdMultipler,
		tradingCfg.PriceRange,
		tradingCfg.PriceChangeThreshold,
	)
	riskManager := risk.NewManager(checker, pauseDuration)
	pnlTracker, err := pnl.NewTrackerWithPersistence("pnl_state.json")
	if err != nil {
		log.Warn("Could not load persisted PnL", "error", err)
	}
	pnlTracker.Reset()

	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		fmt.Println("\nStopping bot gracefully...")
		orderManager.CancelAllOpenOrders(ctx)
		streamer.Close()
		cancel()
	}()

	tickerCh, tickerErrCh, err := streamer.StreamTicker(ctx, cfg.Trading.Pair)
	if err != nil {
		log.Error("Failed to start ticker stream: ", err)
		return
	}

	orderCh, userErrCh, err := streamer.StreamUserData(ctx)
	if err != nil {
		log.Error("Failed to start user data stream: ", err)
		return
	}

	go gridTrader.Start(ctx)

	time.Sleep(2 * time.Second)
	if err := orderManager.SyncOrderStatuses(ctx); err != nil {
		log.Warn("Initial sync failed (non-fatal)", "error", err)
	}

	balanceTicker := time.NewTicker(30 * time.Second)
	defer balanceTicker.Stop()

	safetyTicker := time.NewTicker(5 * time.Minute)
	defer safetyTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("Context cancelled, shutting down...")
			fmt.Println("Bot stopped.")
			return

		case ticker, ok := <-tickerCh:
			if !ok {
				tickerCh = nil
				log.Warn("Ticker stream ended")
				continue
			}
			currentPrice = ticker.Price

		case err, ok := <-tickerErrCh:
			if !ok {
				tickerErrCh = nil
				continue
			}
			log.Warn("Ticker stream error", "err", err)

		case orderUpdate, ok := <-orderCh:
			if !ok {
				orderCh = nil
				log.Warn("User data stream ended")
				continue
			}
			orderManager.HandleOrderUpdate(ctx, orderUpdate)
			baseBal, _ = client.GetBalance(ctx, baseAsset)
			quoteBal, _ = client.GetBalance(ctx, quoteAsset)

		case err, ok := <-userErrCh:
			if !ok {
				userErrCh = nil
				continue
			}
			log.Warn("User data stream error", "err", err)

		case <-safetyTicker.C:
			log.Debug("Safety sync of order statuses")
			if err := orderManager.SyncOrderStatuses(ctx); err != nil {
				log.Error("Safety sync failed", "error", err)
			}

		case <-balanceTicker.C:
			if riskManager.State() == risk.StatePaused {
				portfolio := pnl.Portfolio{
					BaseFree:    baseBal.Free,
					BaseLocked:  baseBal.Locked,
					QuoteFree:   quoteBal.Free,
					QuoteLocked: quoteBal.Locked,
					Price:       currentPrice,
				}
				netWorth := pnl.CalculateNetWorth(portfolio)
				snap := pnlTracker.Record(netWorth, initialCapital)

				action := riskManager.Evaluate(snap.Profit, snap.MaxProfit, currentPrice, lastGridCenter)

				log.Info("Price check during pause",
					"last", fmt.Sprintf("%.2f", riskManager.LastPausePrice()),
					"now", fmt.Sprintf("%.2f", currentPrice),
				)

				switch action {
				case risk.ActionResume:
					log.Info("Significant price movement. Resuming trading.")
					gridTrader.ShiftGrid(ctx, currentPrice)
					lastGridCenter = currentPrice
					pnlTracker.ResetMaxProfit()
				case risk.ActionWait:
					log.Info("Insufficient movement. Continuing pause...")
				}
				continue
			}

			baseBal, err = client.GetBalance(ctx, baseAsset)
			if err != nil {
				log.Error("Failed to get base asset balance", "asset", baseAsset, "error", err)
			}

			quoteBal, err = client.GetBalance(ctx, quoteAsset)
			if err != nil {
				log.Error("Failed to get quote asset balance", "asset", quoteAsset, "error", err)
			}

			portfolio := pnl.Portfolio{
				BaseFree:    baseBal.Free,
				BaseLocked:  baseBal.Locked,
				QuoteFree:   quoteBal.Free,
				QuoteLocked: quoteBal.Locked,
				Price:       currentPrice,
			}
			netWorth := pnl.CalculateNetWorth(portfolio)
			snap := pnlTracker.Record(netWorth, initialCapital)
			basePct, quotePct := pnl.CalculateAllocation(portfolio)

			log.Info("Portfolio breakdown",
				"baseAsset", baseAsset,
				"baseFree", fmt.Sprintf("%.6f", baseBal.Free),
				"baseLocked", fmt.Sprintf("%.6f", baseBal.Locked),
				"baseValueUSD", fmt.Sprintf("%.2f", (baseBal.Free+baseBal.Locked)*currentPrice),
				"quoteAsset", quoteAsset,
				"quoteFree", fmt.Sprintf("%.2f", quoteBal.Free),
				"quoteLocked", fmt.Sprintf("%.2f", quoteBal.Locked),
				"quoteValueUSD", fmt.Sprintf("%.2f", quoteBal.Free+quoteBal.Locked),
				"totalValueUSD", fmt.Sprintf("%.2f", netWorth),
				"basePct", fmt.Sprintf("%.2f%%", basePct),
				"quotePct", fmt.Sprintf("%.2f%%", quotePct),
			)

			log.Info("Profit status",
				"profitUSD", fmt.Sprintf("%.2f", snap.Profit),
				"maxProfitUSD", fmt.Sprintf("%.2f", snap.MaxProfit),
				"drawdownUSD", fmt.Sprintf("%.2f", snap.Drawdown),
				"drawdownPct", fmt.Sprintf("%.2f%%", pnl.CalculateDrawdownPct(snap.Drawdown, snap.MaxProfit)),
				"shiftsUsed", fmt.Sprintf("%d/%d", riskManager.ShiftCount(), tradingCfg.MaxShifts),
			)

			log.Info("Price change",
				"init", fmt.Sprintf("%.2f", lastGridCenter),
				"current", fmt.Sprintf("%.2f", currentPrice),
				"delta", fmt.Sprintf("%.2f", currentPrice-lastGridCenter))

			action := riskManager.Evaluate(snap.Profit, snap.MaxProfit, currentPrice, lastGridCenter)

			switch action {
			case risk.ActionShift:
				log.Warn("Shifting grid.",
					"reason", "drawdown or price movement",
					"shifts", riskManager.ShiftCount(),
					"limit", tradingCfg.MaxShifts)

				gridTrader.ShiftGrid(ctx, currentPrice)
				lastGridCenter = currentPrice
				snap = pnlTracker.Record(netWorth, initialCapital)
				pnlTracker.ResetMaxProfit()

			case risk.ActionPause:
				log.Warn("Max loss exceeded. Entering pause mode.",
					"drawdown", fmt.Sprintf("%.2f", snap.Drawdown),
					"allowed", fmt.Sprintf("%.2f", tradingCfg.MaxLoss),
					"pause", pauseDuration)

				orderManager.CancelAllOpenOrders(ctx)
			}
		}
	}
}
