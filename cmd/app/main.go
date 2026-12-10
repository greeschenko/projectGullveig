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
	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		os.Stderr.WriteString("Failed to load config: " + err.Error() + "\n")
		return
	}

	log := logger.NewLogger(cfg.LogFile, cfg.LogFormat)

	client, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Error("Failed to init Binance client: ", err)
		return
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	baseAsset, quoteAsset := utils.ParsePair(cfg.Trading.Pair)

	baseBal, quoteBal, err := getBalances(ctx, client, baseAsset, quoteAsset)
	if err != nil {
		log.Error("Failed to get asset balances", "error", err)
		return
	}

	tickerData, err := client.GetTicker(ctx, cfg.Trading.Pair)
	if err != nil {
		log.Error("Failed to get ticker price", "symbol", cfg.Trading.Pair, "error", err)
		return
	}

	lastGridCenter := tickerData.Price

	initialPortfolio := pnl.Portfolio{
		BaseFree:    baseBal.Free,
		BaseLocked:  baseBal.Locked,
		QuoteFree:   quoteBal.Free,
		QuoteLocked: quoteBal.Locked,
		Price:       tickerData.Price,
	}
	initialCapital := pnl.CalculateNetWorth(initialPortfolio)

	log.Info("🚀 Initial capital calculated",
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

	if remaining := orderManager.Store.List(); len(remaining) > 0 {
		log.Warn("Clearing remaining old orders before placing new grid", "count", len(remaining))
		orderManager.CancelAllOpenOrders(ctx)
	}

	openOrders, err := client.ListOpenOrders(ctx, cfg.Trading.Pair)
	if err != nil {
		log.Warn("Failed to list open orders on exchange", "error", err)
	} else if len(openOrders) > 0 {
		log.Warn("Force-cancelling orphaned orders on exchange", "count", len(openOrders))
		for _, o := range openOrders {
			if err := client.CancelOrder(ctx, o.Symbol, o.ID); err != nil {
				log.Warn("Failed to cancel orphaned order", "id", o.ID, "error", err)
			}
		}
	}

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

	defer func() {
		orders := orderManager.Store.List()
		if len(orders) > 0 {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cleanupCancel()
			log.Info("Force-cleaning remaining orders", "count", len(orders))
			orderManager.CancelAllOpenOrders(cleanupCtx)
		}
		log.Sync()
		log.Close()
	}()

	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		<-c
		log.Info("Stopping bot gracefully")
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		count := len(orderManager.Store.List())
		orderManager.CancelAllOpenOrders(cleanupCtx)
		log.Info("Cancelled orders", "count", count)
		log.Sync()
		time.Sleep(200 * time.Millisecond)
		stop()
	}()

	if err := gridTrader.Start(ctx); err != nil {
		log.Error("Failed to start grid trader", "error", err)
		return
	}

	if err := orderManager.SyncOrderStatuses(ctx); err != nil {
		log.Warn("Initial sync failed", "error", err)
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("Bot stopped")
			return

		case <-ticker.C:
			if err := orderManager.SyncOrderStatuses(ctx); err != nil {
				log.Warn("Failed to sync order statuses", "error", err)
			}

			tickerData, err := client.GetTicker(ctx, cfg.Trading.Pair)
			if err != nil {
				log.Warn("⚠️ Failed to fetch ticker price", "symbol", cfg.Trading.Pair, "error", err)
				continue
			}

			baseBal, quoteBal, err = getBalances(ctx, client, baseAsset, quoteAsset)
			if err != nil {
				log.Error("Failed to get asset balances", "error", err)
				continue
			}

			currentPrice := tickerData.Price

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

			log.Info("📦 Portfolio breakdown",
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

			log.Info("📊 Profit status",
				"profitUSD", fmt.Sprintf("%.2f", snap.Profit),
				"maxProfitUSD", fmt.Sprintf("%.2f", snap.MaxProfit),
				"drawdownUSD", fmt.Sprintf("%.2f", snap.Drawdown),
				"drawdownPct", fmt.Sprintf("%.2f%%", pnl.CalculateDrawdownPct(snap.Drawdown, snap.MaxProfit)),
				"shiftsUsed", fmt.Sprintf("%d/%d", riskManager.ShiftCount(), tradingCfg.MaxShifts),
			)

			delta := currentPrice - lastGridCenter
			direction := "🟢"
			if delta < 0 {
				direction = "🔴"
			}
			log.Info("📊 Price change",
				"init", fmt.Sprintf("%.2f", lastGridCenter),
				"current", fmt.Sprintf("%.2f", currentPrice),
				"delta", fmt.Sprintf("%s %.2f", direction, delta))

			action := riskManager.Evaluate(snap.Profit, snap.MaxProfit, currentPrice, lastGridCenter)

			switch action {
			case risk.ActionShift:
				log.Warn("⚠️ Shifting grid.",
					"reason", "drawdown or price movement",
					"shifts", riskManager.ShiftCount(),
					"limit", tradingCfg.MaxShifts)

				gridTrader.ShiftGrid(ctx, currentPrice)
				riskManager.RecordShift()
				lastGridCenter = currentPrice
				snap = pnlTracker.Record(netWorth, initialCapital)
				pnlTracker.ResetMaxProfit()

			case risk.ActionPause:
				log.Warn("⏸️ Max loss exceeded. Entering pause mode.",
					"drawdown", fmt.Sprintf("%.2f", snap.Drawdown),
					"allowed", fmt.Sprintf("%.2f", tradingCfg.MaxLoss),
					"pause", pauseDuration)

				orderManager.SetPaused(true)
				orderManager.CancelAllOpenOrders(ctx)

			case risk.ActionResume:
				log.Warn("▶️ Resuming trading after pause")
				orderManager.SetPaused(false)
				gridTrader.ShiftGrid(ctx, currentPrice)
				riskManager.RecordShift()
				lastGridCenter = currentPrice
				snap = pnlTracker.Record(netWorth, initialCapital)
				pnlTracker.ResetMaxProfit()

			case risk.ActionWait:
			}
		}
	}
}

// getBalances fetches base and quote balances with a single GetAccount call.
// It returns an error if the fetch fails or either asset is absent, so callers
// never receive nil balances alongside a nil error.
func getBalances(ctx context.Context, client exchange.Client, baseAsset, quoteAsset string) (*exchange.Balance, *exchange.Balance, error) {
	account, err := client.GetAccount(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get account: %w", err)
	}

	baseBal, ok := account[baseAsset]
	if !ok {
		return nil, nil, fmt.Errorf("asset %s not found in account", baseAsset)
	}
	quoteBal, ok := account[quoteAsset]
	if !ok {
		return nil, nil, fmt.Errorf("asset %s not found in account", quoteAsset)
	}

	return baseBal, quoteBal, nil
}
