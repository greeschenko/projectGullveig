package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	mcpserverlib "github.com/mark3labs/mcp-go/server"

	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/mcpbridge"
	"greeschenko/projectGullveig/internal/mcpserver"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/opencode"
	"greeschenko/projectGullveig/internal/persist"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/utils"
	"greeschenko/projectGullveig/internal/web"
)

func main() {
	addr := flag.String("addr", config.DefaultDaemonAddr, "HTTP listen address")
	allowLive := flag.Bool("allow-live", false, "allow live trading (required when mode=live)")
	apiToken := flag.String("token", "", "optional bearer token required for API/UI/WS")
	dryRun := flag.Bool("dry-run", false, "simulate orders without sending them to the exchange")
	alertWebhook := flag.String("alert-webhook", "", "optional webhook URL for operational alerts")
	alertTelegramToken := flag.String("alert-telegram-token", "", "optional Telegram bot token for alerts")
	alertTelegramChat := flag.String("alert-telegram-chat", "", "optional Telegram chat id for alerts")
	opencodeBin := flag.String("opencode-bin", "", "opencode CLI binary path (default: discover in PATH)")
	chatDir := flag.String("chat-dir", ".gullveig-chat", "embedded chat workspace directory")
	chatDisabled := flag.Bool("chat-disabled", false, "disable embedded OpenCode chat")
	flag.Parse()

	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		os.Stderr.WriteString("Failed to load config: " + err.Error() + "\n")
		os.Exit(1)
	}

	log := logger.NewLogger(cfg.LogFile, cfg.LogFormat)

	if cfg.Mode == "live" && !*allowLive {
		log.Error("Refusing to start in live mode without --allow-live")
		return
	}

	client, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Error("Failed to init Binance client: ", err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tracker := observability.NewTracker()
	if *alertWebhook != "" || (*alertTelegramToken != "" && *alertTelegramChat != "") {
		tracker.SetNotifier(&observability.Notifier{
			WebhookURL: *alertWebhook, TelegramToken: *alertTelegramToken, TelegramChatID: *alertTelegramChat,
		})
	}
	forwardReg := observability.NewForwardRegistry()
	chatMgr := opencode.NewManager(opencode.Config{
		Bin: *opencodeBin, Workspace: *chatDir, MCPURL: uiBaseURL(*addr) + "/mcp",
		MCPToken: *apiToken, Disabled: *chatDisabled,
	})
	defer chatMgr.Stop()
	chatSvc := chat.NewService(chatMgr)

	baseAsset, quoteAsset := utils.ParsePair(cfg.Trading.Pair)
	acc, err := client.GetAccount(ctx)
	if err != nil {
		log.Error("Failed to fetch account for budget", "error", err)
		return
	}
	var quoteFree float64
	if bal, ok := acc[quoteAsset]; ok {
		quoteFree = bal.Free
	}
	baseAssets := baseAssetsForConfig(cfg)
	baseFrees := make(map[string]float64, len(baseAssets))
	for _, asset := range baseAssets {
		if bal, ok := acc[asset]; ok {
			baseFrees[asset] = bal.Free
		}
	}
	log.Info("Budget from account", "quoteAsset", quoteAsset, "quoteFree", quoteFree, "baseAssets", baseFrees)

	// Clean slate: cancel any orders left on the exchange (e.g. after a crash)
	// before restoring bots, so we never double up exposure.
	cancelOrphanOrders(ctx, client, cfg.TradableSymbols(), log)

	gridProtection := gridProtectionFromConfig(cfg)
	strategies := exec.StrategiesWithProtection(gridProtection)
	brokerFactory := func(symbol string) strategy.Broker {
		if *dryRun {
			return exec.NewDryRunBroker()
		}
		b := exec.NewExchangeBroker(client, symbol)
		b.SetFeeRate(cfg.FeeRate())
		return b
	}
	marketFactory := func(symbol string) core.MarketFunc { return exec.TickerMarket(client, symbol) }
	strategyFactory := func(name string, broker strategy.Broker) (strategy.Strategy, error) {
		newFn, ok := strategies[name]
		if !ok {
			return nil, fmt.Errorf("unknown strategy %q", name)
		}
		return newFn(broker), nil
	}

	mgr := manager.NewWithBaseAssets(quoteFree, baseFrees, brokerFactory, marketFactory, strategyFactory)
	mgr.SetRootContext(ctx)
	mgr.SetMode(cfg.Mode)
	mgr.SetAlertSink(func(severity, alertType, message string) {
		tracker.Raise(observability.Alert{Severity: severity, Type: alertType, Message: message})
	})

	maxBots, maxPerBot, maxPct, maxPair, maxDD := cfg.RiskSettings()
	mgr.SetLimits(manager.RiskLimits{
		MaxBots:              maxBots,
		MaxPerBotBudget:      maxPerBot,
		MaxTotalBudgetPct:    maxPct,
		MaxPairExposure:      maxPair,
		GlobalMaxDrawdownPct: maxDD,
	})
	log.Info("Grid protection defaults", "maxLoss", gridProtection.MaxLoss, "maxShifts", gridProtection.MaxShifts, "pauseDuration", gridProtection.PauseDuration, "priceChangeThreshold", gridProtection.PriceChangeThreshold, "shiftThresholdMultiplier", gridProtection.ShiftThresholdMultiplier, "minShiftInterval", gridProtection.MinShiftInterval)
	log.Info("Risk limits", "maxBots", maxBots, "maxPerBotBudget", maxPerBot, "maxTotalBudgetPct", maxPct, "maxPairExposure", maxPair, "globalMaxDrawdownPct", maxDD, "mode", cfg.Mode)

	if cfg.Mode == "live" {
		// Live handshake: boot halted; an operator must explicitly POST /resume.
		mgr.Halt()
		log.Info("Live mode: trading HALTED; POST /resume to confirm trading")
	}

	var st *store.Store
	if opened, err := store.Open(cfg.DBFile()); err != nil {
		log.Warn("Could not open state DB; running without persistence", "error", err)
	} else {
		st = opened
		defer st.Close()
		mgr.SetPersistence(persist.New(st))
		log.Info("State DB opened", "path", cfg.DBFile())
		if raw, ok, _ := st.GetSetting("risk"); ok {
			var l manager.RiskLimits
			if err := json.Unmarshal([]byte(raw), &l); err == nil {
				mgr.SetLimits(l)
				log.Info("Loaded risk limits from DB")
			}
		}
		restoreBots(ctx, mgr, st, client, cfg, log)
	}

	go mgr.RunSync(ctx, 5*time.Second)

	apiServer := api.New(mgr, exec.SymbolPrice(client))
	apiServer.SetChat(chatSvc)
	apiServer.SetStrategies(func() any { return exec.StrategyCatalog() })
	apiServer.SetKlines(client.GetKlines)
	apiServer.SetSymbols(cfg.TradableSymbols())
	newsSvc := news.NewService(news.DefaultFeeds, 5*time.Minute)
	apiServer.SetNews(func(ctx context.Context, symbol string, windowHours int) (news.Summary, error) {
		return newsSvc.Sentiment(ctx, symbol, windowHours)
	})
	apiServer.SetTracker(tracker)
	apiServer.SetForwardRegistry(forwardReg)
	if st != nil {
		apiServer.SetEquity(func(botID string, limit int) (any, error) {
			return st.ListEquity(botID, limit)
		})
		apiServer.SetAudit(func(limit int) (any, error) { return st.ListAudit(limit) })
		apiServer.SetTrades(func(botID string, limit int) (any, error) { return st.ListTrades(botID, limit) })
		apiServer.SetEquityTotals(func(limit int) (any, error) { return st.ListEquityTotals(limit) })
		apiServer.SetDecisions(func(limit int) (any, error) { return st.ListDecisions(limit) })
		apiServer.SetDecisionSaver(func(summary, rationale, action, agent, session string) (int64, error) {
			now := time.Now()
			id, err := st.SaveDecisionFull(summary, rationale, action, agent, session, now)
			if err == nil {
				actor := agent
				if actor == "" {
					actor = "agent"
				}
				_ = st.RecordAudit(actor, "agent.decision", fmt.Sprintf("#%d %s session=%s", id, action, session), now)
			}
			return id, err
		})
		apiServer.SetAgentActionSaver(func(in api.AgentActionInput) (int64, error) {
			return st.SaveAgentAction(store.AgentAction{
				TS: time.Now(), Agent: in.Agent, Session: in.Session, DecisionID: in.DecisionID,
				Tool: in.Tool, Args: in.Args, Result: in.Result, Error: in.Error,
				DurationMS: in.DurationMS, Mutating: in.Mutating,
			})
		})
		apiServer.SetAgentActions(func(decisionID int64, limit int) (any, error) {
			return st.ListAgentActions(decisionID, limit)
		})
		apiServer.SetSettingsSaver(func(l manager.RiskLimits) error {
			b, err := json.Marshal(l)
			if err != nil {
				return err
			}
			return st.SetSetting("risk", string(b))
		})
	}
	bus := events.NewBus(200)
	apiServer.SetBus(bus)
	mgr.SetEventSink(func(eventType string, data map[string]any) {
		bus.Publish(events.Event{Type: eventType, Data: data})
	})
	webServer := web.New(mgr, bus)
	webServer.SetSymbols(cfg.TradableSymbols())
	webServer.SetGridDefaults(gridProtection)
	webServer.SetMode(cfg.Mode)
	webServer.SetAuthEnabled(*apiToken != "")
	webServer.SetListenAddr(*addr)
	if *apiToken == "" {
		log.Warn("No -token set: UI/API/MCP have no authentication; use -addr 127.0.0.1:18090 or set -token", "addr", *addr)
	}
	webServer.SetReconcileStatus(tracker.Reconcile)
	webServer.SetAlerts(tracker.Alerts)
	webServer.SetForward(forwardReg.All)
	webServer.SetForecast(func(ctx context.Context, symbol, interval string) (forecast.Forecast, error) {
		ks, err := client.GetKlines(ctx, symbol, interval, 200)
		if err != nil {
			return forecast.Forecast{}, err
		}
		return forecast.Analyze(symbol, interval, ks, forecast.Params{FeeRate: cfg.FeeRate(), GridSize: 20}), nil
	})
	webServer.SetNews(func(ctx context.Context, symbol string, windowHours int) (news.Summary, error) {
		return newsSvc.Sentiment(ctx, symbol, windowHours)
	})
	webServer.SetLogs(func(lines int) ([]string, error) {
		return observability.TailFile(cfg.LogFile, lines)
	})
	webServer.SetStats(func(ctx context.Context, symbol string) (market.Stats, error) {
		ks, err := client.GetKlines(ctx, symbol, "1h", 200)
		if err != nil {
			return market.Stats{}, err
		}
		st := market.Summarize(symbol, ks)
		if bid, ask, err := client.GetBestBidAsk(ctx, symbol); err == nil {
			st.SpreadPct = market.SpreadPct(bid, ask)
		}
		return st, nil
	})
	webServer.SetBacktest(func(ctx context.Context, p web.BacktestParams) (backtest.Result, error) {
		ks, err := client.GetKlines(ctx, p.Symbol, p.Interval, p.Limit)
		if err != nil {
			return backtest.Result{}, err
		}
		return backtest.RunGridResult(ks, backtest.SimConfig{
			PriceRange:  p.PriceRange,
			GridSize:    p.GridSize,
			TradeAmount: p.TradeAmount,
			FeeRate:     p.Fee,
			BudgetQuote: 10000, BudgetBase: 1,
			Protection: p.Protection,
		})
	})
	if st != nil {
		webServer.SetEquity(func(botID string, limit int) (any, error) {
			return st.ListEquity(botID, limit)
		})
		webServer.SetAudit(func(limit int) ([]store.AuditRecord, error) { return st.ListAudit(limit) })
		webServer.SetTrades(func(botID string, limit int) ([]store.TradeRecord, error) { return st.ListTrades(botID, limit) })
		webServer.SetDecisions(func(limit int) ([]store.DecisionRecord, error) { return st.ListDecisions(limit) })
		webServer.SetEquityTotals(func(limit int) ([]store.EquityTotal, error) { return st.ListEquityTotals(limit) })
		webServer.SetBotArchive(func(id string) (web.ArchivedBot, bool) {
			rec, ok, err := st.GetBot(id)
			if err != nil || !ok {
				return web.ArchivedBot{}, false
			}
			first, last, err := st.FirstLastEquity(id)
			if err != nil {
				first, last = nil, nil
			}
			return web.ArchivedBot{Record: rec, First: first, Last: last}, true
		})
		webServer.SetSettingsSaver(func(l manager.RiskLimits) error {
			b, err := json.Marshal(l)
			if err != nil {
				return err
			}
			return st.SetSetting("risk", string(b))
		})
	}

	root := http.NewServeMux()
	apiServer.Register(root)
	apiServer.Mount(root, "/api")
	webServer.Register(root)
	mcpClient := mcpbridge.New(uiBaseURL(*addr))
	if *apiToken != "" {
		mcpClient.SetToken(*apiToken)
	}
	mcpSrv := mcpserver.NewWithOptions(mcpClient, mcpserver.Options{Agent: "ui-chat", Session: "web-ui"})
	mcpHTTP := mcpserverlib.NewStreamableHTTPServer(mcpSrv)
	root.Handle("/mcp", mcpHTTP)
	root.Handle("/mcp/", mcpHTTP)

	// Reconciliation: expected (virtual) balances vs the real account.
	reconcileFn := func(ctx context.Context) (api.Reconcile, error) {
		acc, err := client.GetAccount(ctx)
		if err != nil {
			tracker.RecordReconcileError(err)
			tracker.Raise(observability.Alert{Severity: observability.SeverityWarning, Type: "reconcile_error", Message: err.Error()})
			return api.Reconcile{}, err
		}
		qe, expectedBases := mgr.ExpectedAssetBalances()
		var qa float64
		if b := acc[quoteAsset]; b != nil {
			qa = b.Free + b.Locked
		}
		assetSet := map[string]bool{}
		for a := range expectedBases {
			assetSet[a] = true
		}
		for _, sym := range cfg.TradableSymbols() {
			a, _ := utils.ParsePair(sym)
			if a != "" {
				assetSet[a] = true
			}
		}
		assets := make([]observability.AssetReconcile, 0, len(assetSet))
		for _, a := range sortedKeys(assetSet) {
			exp := expectedBases[a]
			var act float64
			if b := acc[a]; b != nil {
				act = b.Free + b.Locked
			}
			assets = append(assets, observability.AssetReconcile{Asset: a, Expected: exp, Actual: act, Drift: act - exp})
		}
		var be, ba float64
		for _, a := range assets {
			if a.Asset == baseAsset {
				be, ba = a.Expected, a.Actual
				break
			}
		}
		st := observability.ReconcileStatus{
			CheckedAt: time.Now().UTC(), QuoteExpected: qe, QuoteActual: qa,
			BaseExpected: be, BaseActual: ba, Assets: assets,
		}
		tracker.RecordReconcile(st)
		if cur := tracker.Reconcile(); !cur.OK {
			var parts []string
			parts = append(parts, fmt.Sprintf("quoteDrift=%+.4f", cur.QuoteDrift))
			for _, a := range cur.Assets {
				if !a.OK {
					parts = append(parts, fmt.Sprintf("%sDrift=%+.6f", a.Asset, a.Drift))
				}
			}
			if len(parts) == 1 {
				parts = append(parts, fmt.Sprintf("baseDrift=%+.6f", cur.BaseDrift))
			}
			tracker.Raise(observability.Alert{
				Severity: observability.SeverityWarning, Type: "reconcile_drift",
				Message: strings.Join(parts, " "),
			})
		}
		return api.Reconcile{QuoteExpected: qe, QuoteActual: qa, BaseExpected: be, BaseActual: ba, Assets: assets}, nil
	}
	apiServer.SetReconcile(reconcileFn)

	httpServer := &http.Server{Addr: *addr, Handler: api.RequireToken(root, *apiToken)}

	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				r, err := reconcileFn(ctx)
				if err != nil {
					continue
				}
				qd := r.QuoteActual - r.QuoteExpected
				bd := r.BaseActual - r.BaseExpected
				drift := math.Abs(qd) > 1 || math.Abs(bd) > 0.001
				assetDrifts := map[string]any{}
				for _, a := range r.Assets {
					d := a.Actual - a.Expected
					assetDrifts[a.Asset] = d
					if math.Abs(d) > 0.001 {
						drift = true
					}
				}
				if drift {
					log.Warn("Reconciliation drift", "quoteDrift", qd, "baseDrift", bd, "assetDrifts", assetDrifts)
				}
				bus.Publish(events.Event{Type: "reconcile", Data: map[string]any{
					"quoteDrift": qd, "baseDrift": bd, "assetDrifts": assetDrifts,
				}})
			}
		}
	}()

	// Publish a periodic budget snapshot and watch kill-switch transitions.
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		lastHalted := mgr.Halted()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				bus.Publish(events.Event{Type: "budget", Data: map[string]any{
					"reservedQuote":  mgr.ReservedQuote(),
					"availableQuote": mgr.AvailableQuote(),
					"bots":           len(mgr.List()),
				}})
				halted := mgr.Halted()
				if halted != lastHalted {
					if halted {
						tracker.Raise(observability.Alert{Severity: observability.SeverityCritical, Type: "trading_halted", Message: "kill switch engaged"})
					} else {
						tracker.Raise(observability.Alert{Severity: observability.SeverityInfo, Type: "trading_resumed", Message: "kill switch disengaged"})
					}
					lastHalted = halted
				}
			}
		}
	}()

	// Alert if a forwarded forward-run summary stops updating.
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				for _, name := range forwardReg.StaleNames(3 * time.Hour) {
					tracker.Raise(observability.Alert{
						Severity: observability.SeverityWarning, Type: "forward_stale:" + name,
						Message: "forward summary is stale: " + name,
					})
				}
			}
		}
	}()

	uiBase := uiBaseURL(*addr)
	fmt.Printf("Gullveig UI: %s/\n", uiBase)
	fmt.Printf("Gullveig MCP: %s/mcp\n", uiBase)
	if *apiToken != "" {
		fmt.Printf("Auth: open %s/?token=<token> once (cookie session)\n", uiBase)
	}
	if *chatDisabled {
		fmt.Println("Chat: disabled (-chat-disabled)")
	} else {
		fmt.Printf("Chat: workspace %s (opencode backend; opens with UI)\n", *chatDir)
	}
	go func() {
		log.Info("gullveigd listening", "addr", *addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("HTTP server error", "error", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Info("Shutting down gullveigd")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()

	if err := mgr.StopAll(shutdownCtx); err != nil {
		log.Warn("Error stopping bots during shutdown", "error", err)
	}
	chatMgr.Stop()
	webServer.Hub().Close()
	bus.Publish(events.Event{Type: "daemon.stopped", Data: map[string]any{}})
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("HTTP server shutdown error", "error", err)
	}
	cancel()
	log.Sync()
	log.Close()
}

// cancelOrphanOrders cancels every open order for the given symbols.
func cancelOrphanOrders(ctx context.Context, client exchange.Client, symbols []string, log *logger.Logger) {
	for _, symbol := range symbols {
		orders, err := client.ListOpenOrders(ctx, symbol)
		if err != nil {
			log.Warn("Orphan cleanup: cannot list orders", "symbol", symbol, "error", err)
			continue
		}
		cancelled := 0
		for _, o := range orders {
			if err := client.CancelOrder(ctx, o.Symbol, o.ID); err != nil {
				log.Warn("Orphan cleanup: cancel failed", "id", o.ID, "error", err)
				continue
			}
			cancelled++
		}
		if cancelled > 0 {
			log.Info("Cancelled orphan orders on startup", "symbol", symbol, "count", cancelled)
		}
	}
}

// restoreBots restarts bots that were running when the daemon last stopped.
func restoreBots(ctx context.Context, mgr *manager.Manager, st *store.Store, client exchange.Client, cfg *config.Config, log *logger.Logger) {
	recs, err := st.ListBots()
	if err != nil {
		log.Warn("Could not read bots for restore", "error", err)
		return
	}
	restored := 0
	for _, b := range recs {
		if b.Status != "running" {
			continue
		}
		var params map[string]any
		if b.ParamsJSON != "" {
			_ = json.Unmarshal([]byte(b.ParamsJSON), &params)
		}
		tk, err := client.GetTicker(ctx, b.Symbol)
		if err != nil {
			log.Warn("Restore: price unavailable", "id", b.ID, "symbol", b.Symbol, "error", err)
			continue
		}
		_, err = mgr.Start(ctx, manager.StartRequest{
			ID:          b.ID,
			Symbol:      b.Symbol,
			Strategy:    b.Strategy,
			Params:      params,
			BudgetQuote: b.BudgetQuote,
			BudgetBase:  b.BudgetBase,
			Interval:    cfg.Tick(),
			StartPrice:  tk.Price,
		})
		if err != nil {
			log.Warn("Restore failed", "id", b.ID, "error", err)
			continue
		}
		restored++
		log.Info("Restored bot", "id", b.ID, "symbol", b.Symbol)
	}
	if restored > 0 {
		log.Info("Restore complete", "count", restored)
	}
}

// uiBaseURL converts a listen address into a browser-reachable loopback URL.
func uiBaseURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// gridProtectionFromConfig builds grid protection defaults from config.yaml.
// Missing/zero config fields fall back to safe defaults; per-bot params can
// still override (and explicitly disable with 0).
func gridProtectionFromConfig(cfg *config.Config) strategy.GridProtection {
	p := strategy.DefaultGridProtection()
	if cfg == nil {
		return p
	}
	t := cfg.Trading
	if t.MaxLoss > 0 {
		p.MaxLoss = t.MaxLoss
	}
	if t.MaxLossPct > 0 {
		p.MaxLossPct = t.MaxLossPct
	}
	if t.MaxShifts > 0 {
		p.MaxShifts = t.MaxShifts
	}
	if t.PriceChangeThreshold > 0 {
		p.PriceChangeThreshold = t.PriceChangeThreshold
	}
	if t.ShiftThresholdMultiplier > 0 {
		p.ShiftThresholdMultiplier = t.ShiftThresholdMultiplier
	}
	p.PauseDuration = cfg.PauseDurationParsed()
	p.MinShiftInterval = cfg.MinShiftCooldown()
	return p
}

// baseAssetsForConfig returns unique base assets for all configured symbols.
func baseAssetsForConfig(cfg *config.Config) []string {
	seen := map[string]bool{}
	var out []string
	for _, sym := range cfg.TradableSymbols() {
		a, _ := utils.ParsePair(sym)
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
