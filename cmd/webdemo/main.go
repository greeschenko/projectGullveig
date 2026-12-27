package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/analytics"
	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/automation"
	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/exec"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/portfolio"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/watch"
	"greeschenko/projectGullveig/internal/web"
)

// demoChatBackend is an in-memory chat backend for e2e tests (no OpenCode).
type demoChatBackend struct {
	mu          sync.Mutex
	model       chat.ModelRef
	messages    []chat.Message
	interrupted bool
}

func (d *demoChatBackend) Status(context.Context) (*chat.Status, error) {
	st := chat.Status{Available: true, Workspace: ".webdemo-chat", SessionID: "demo-session"}
	return &st, nil
}
func (d *demoChatBackend) EnsureSession(context.Context) (*chat.Session, error) {
	return &chat.Session{ID: "demo-session", Title: "Demo chat", Agent: "gullveig-trader"}, nil
}
func (d *demoChatBackend) Models(context.Context) ([]chat.Model, *chat.ModelRef, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.model.ID == "" {
		d.model = chat.ModelRef{ID: "demo-model", ProviderID: "demo"}
	}
	m := d.model
	return []chat.Model{
		{ID: "demo-model", ProviderID: "demo", ModelID: "demo-model", Name: "Demo Model"},
		{ID: "demo-pro", ProviderID: "demo", ModelID: "demo-pro", Name: "Demo Pro"},
	}, &m, nil
}
func (d *demoChatBackend) SetModel(_ context.Context, ref chat.ModelRef) error {
	d.mu.Lock()
	d.model = ref
	d.mu.Unlock()
	return nil
}
func (d *demoChatBackend) Messages(context.Context) ([]chat.Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]chat.Message, len(d.messages))
	copy(out, d.messages)
	return out, nil
}

func demoIsSlow(text string) bool {
	t := strings.ToLower(text)
	return strings.HasPrefix(strings.TrimSpace(text), "[SCHEDULED AGENT REVIEW") ||
		strings.Contains(t, "long analysis") || strings.Contains(t, "slow analysis")
}

func (d *demoChatBackend) setInterrupted(v bool) {
	d.mu.Lock()
	d.interrupted = v
	d.mu.Unlock()
}
func (d *demoChatBackend) wasInterrupted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.interrupted
}

func (d *demoChatBackend) promptSlow(ctx context.Context, text string, emit func(chat.Event)) error {
	scheduled := strings.HasPrefix(strings.TrimSpace(text), "[SCHEDULED AGENT REVIEW")
	reply := "Decision: wait — scheduled review sees no qualifying setup yet. Watching conditions."
	if !scheduled {
		reply = "Long analysis complete: **wait** — conditions are still mixed and no bot was started."
	}
	tool := chat.Tool{ID: "slow-1", Name: "gullveig_get_status", Status: "running"}
	emit(chat.Event{Type: "tool", Tool: &tool})
	emit(chat.Event{Type: "delta", Text: ""})
	chunks := []string{}
	for rest := reply; rest != ""; {
		n := 12
		if len(rest) < n {
			n = len(rest)
		}
		chunks = append(chunks, rest[:n])
		rest = rest[n:]
	}
	var assistant strings.Builder
	stopped := false
	for _, chunk := range chunks {
		select {
		case <-ctx.Done():
			stopped = true
		case <-time.After(180 * time.Millisecond):
		}
		if stopped || d.wasInterrupted() {
			stopped = true
			break
		}
		assistant.WriteString(chunk)
		emit(chat.Event{Type: "delta", Text: chunk})
	}
	toolDone := chat.Tool{ID: "slow-1", Name: "gullveig_get_status", Status: "done"}
	if stopped || d.wasInterrupted() {
		toolDone.Status = "error"
	}
	emit(chat.Event{Type: "tool", Tool: &toolDone})
	assistantText := assistant.String()
	if stopped {
		if assistantText != "" {
			assistantText += "\n\n_Stopped by user._"
		} else {
			assistantText = "_Stopped by user._"
		}
	}
	d.mu.Lock()
	d.messages = append(d.messages,
		chat.Message{ID: fmt.Sprintf("u-%d", len(d.messages)+1), Role: "user", Text: text, CreatedAt: time.Now().UnixMilli(), Parts: []chat.MessagePart{{Type: "text", Text: text}}},
		chat.Message{ID: fmt.Sprintf("a-%d", len(d.messages)+1), Role: "assistant", Text: assistantText, CreatedAt: time.Now().UnixMilli(), Parts: []chat.MessagePart{{Type: "text", Text: assistantText}}},
	)
	d.mu.Unlock()
	if stopped {
		emit(chat.Event{Type: "error", Error: "Interrupted"})
		return nil
	}
	emit(chat.Event{Type: "done"})
	return nil
}

func (d *demoChatBackend) Prompt(ctx context.Context, text string, emit func(chat.Event)) error {
	d.setInterrupted(false)
	if demoIsSlow(text) {
		return d.promptSlow(ctx, text, emit)
	}
	tools := []chat.Tool{
		{ID: "c1", Name: "gullveig_get_status", Status: "done"},
		{ID: "c2", Name: "gullveig_start_bot", Status: "error"},
		{ID: "c3", Name: "gullveig_list_bots", Status: "done"},
		{ID: "c4", Name: "gullveig_get_budget", Status: "done"},
	}
	parts := []chat.MessagePart{
		{Type: "text", Text: "**Demo reply:** `" + text + "`\n\n"},
		{Type: "tool", Tool: &tools[0]},
		{Type: "tool", Tool: &tools[1]},
		{Type: "tool", Tool: &tools[2]},
		{Type: "tool", Tool: &tools[3]},
		{Type: "text", Text: "\n\n- tool card works\n\n```\nstatus = ok\n```"},
	}
	d.mu.Lock()
	d.messages = append(d.messages,
		chat.Message{ID: "u-1", Role: "user", Text: text, CreatedAt: time.Now().UnixMilli(), Parts: []chat.MessagePart{{Type: "text", Text: text}}},
		chat.Message{
			ID: "a-1", Role: "assistant",
			Text:  "**Demo reply:** `" + text + "`\n\n\n\n- tool card works\n\n```\nstatus = ok\n```",
			Tools: tools, Parts: parts, CreatedAt: time.Now().UnixMilli(),
		},
	)
	d.mu.Unlock()
	emit(chat.Event{Type: "delta", Text: "**Demo reply:** `"})
	emit(chat.Event{Type: "delta", Text: text + "`"})
	// duplicate running update for c1 must collapse into one tool segment
	emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: "c1", Name: "gullveig_get_status", Status: "running"}})
	emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: "c1", Name: "gullveig_get_status", Status: "running"}})
	emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: "c1", Name: "gullveig_get_status", Status: "done"}})
	for i := 1; i < len(tools); i++ {
		t := tools[i]
		emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: t.ID, Name: t.Name, Status: "running"}})
		emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: t.ID, Name: t.Name, Status: t.Status}})
	}
	emit(chat.Event{Type: "delta", Text: "\n\n- tool card works\n\n```\nstatus = ok\n```"})
	emit(chat.Event{Type: "done"})
	return nil
}
func (d *demoChatBackend) Interrupt(context.Context) error {
	d.setInterrupted(true)
	return nil
}
func (d *demoChatBackend) ReplyPermission(context.Context, string, string) error { return nil }
func (d *demoChatBackend) ResetSession(context.Context) (*chat.Session, error) {
	d.mu.Lock()
	d.messages = nil
	d.interrupted = false
	d.mu.Unlock()
	return &chat.Session{ID: "demo-session", Title: "Demo chat", Agent: "gullveig-trader"}, nil
}

// webdemo runs the control plane against a mock exchange (no network), used by
// the Playwright end-to-end tests.
func main() {
	addr := flag.String("addr", ":18080", "listen address")
	token := flag.String("token", "", "optional bearer/cookie token (for e2e auth tests)")
	screenshots := flag.Bool("screenshots", false, "seed rich demo data for README screenshots")
	flag.Parse()

	mock := exchange.NewMockClient()
	mock.SetTicker("ETHUSDT", 2000)
	if *screenshots {
		mock.SetKlines(richDemoKlines(200))
	}

	strategies := exec.Strategies()
	mgr := manager.NewWithBaseAssets(100000, map[string]float64{"ETH": 100, "BTC": 5},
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
	mgr.SetPriceProvider(exec.SymbolPrice(mock))

	bus := events.NewBus(100)
	tracker := observability.NewTracker()
	tracker.RecordReconcile(observability.ReconcileStatus{
		CheckedAt: time.Now().UTC(), QuoteExpected: 100000, QuoteActual: 100001.5,
		BaseExpected: 100, BaseActual: 100,
	})
	tracker.Raise(observability.Alert{
		Severity: observability.SeverityWarning, Type: "reconcile_drift", Message: "quote drift detected (demo)",
	})
	forwardReg := observability.NewForwardRegistry()
	_, _ = forwardReg.Put("15m", []byte(`{"updatedAt":"2026-12-17T10:00:00Z","forecast":{"overall":{"n":10,"directionHitRate":50}},"news":{"overall":{"n":5}}}`))

	now := time.Now().UTC()
	auditRows := []store.AuditRecord{
		{ID: 1, Actor: "system", Action: "bot.started", Detail: "bot-1", TS: now},
		{ID: 2, Actor: "system", Action: "grid.shifted", Detail: "bot-1 price=1990.0000 center=1990.0000 reason=price_move shifts=1/10", TS: now.Add(-time.Minute)},
	}
	tradeRows := []store.TradeRecord{
		{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 1990, Qty: 0.01, Fee: 0.0199, OrderID: "sim-1", TS: now},
	}
	decisionRows := []store.DecisionRecord{
		{ID: 1, TS: now, Action: "start_bot", Summary: "Start grid", Rationale: "forecast=range; news=neutral", Agent: "webdemo-agent", Session: "demo-1"},
	}
	actionRows := []store.AgentAction{
		{ID: 1, TS: now.Add(time.Second), Agent: "webdemo-agent", Session: "demo-1", DecisionID: 1, Tool: "start_bot", Args: `{"symbol":"ETHUSDT"}`, Result: "started bot bot-1", DurationMS: 12, Mutating: true},
	}
	equityRows := []store.EquityTotal{
		{Bucket: now.Add(-2 * time.Minute).Format("2006-01-02T15:04"), TS: now.Add(-2 * time.Minute), NetWorth: 100000},
		{Bucket: now.Add(-time.Minute).Format("2006-01-02T15:04"), TS: now.Add(-time.Minute), NetWorth: 100010},
	}
	var equityRecords []store.EquityRecord
	if *screenshots {
		auditRows = []store.AuditRecord{
			{ID: 1, Actor: "system", Action: "bot.started", Detail: "bot-1", TS: now.Add(-18 * time.Minute)},
			{ID: 2, Actor: "system", Action: "bot.started", Detail: "bot-2", TS: now.Add(-17 * time.Minute)},
			{ID: 3, Actor: "system", Action: "grid.shifted", Detail: "bot-1 price=1990.0000 center=1990.0000 reason=price_move shifts=1/10", TS: now.Add(-9 * time.Minute)},
			{ID: 4, Actor: "system", Action: "grid.recentered", Detail: "bot-1 price=1992.0000 center=1992.0000 reason=manual shifts=reset", TS: now.Add(-4 * time.Minute)},
			{ID: 5, Actor: "webdemo-agent", Action: "agent.decision", Detail: "#2 stop_bot session=demo-1", TS: now.Add(-2 * time.Minute)},
		}
		tradeRows = []store.TradeRecord{
			{ID: 6, BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 2006, Qty: 0.04, Fee: 0.0802, OrderID: "sim-6", TS: now.Add(-40 * time.Second)},
			{ID: 5, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 1975, Qty: 0.04, Fee: 0.0790, OrderID: "sim-5", TS: now.Add(-10 * time.Minute)},
			{ID: 4, BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 1996, Qty: 0.05, Fee: 0.0998, OrderID: "sim-4", TS: now.Add(-6 * time.Minute)},
			{ID: 3, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 1988, Qty: 0.05, Fee: 0.0994, OrderID: "sim-3", TS: now.Add(-14 * time.Minute)},
			{ID: 2, BotID: "bot-2", Symbol: "BTCUSDT", Side: "BUY", Price: 39920, Qty: 0.001, Fee: 0.0399, OrderID: "sim-2", TS: now.Add(-12 * time.Minute)},
			{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 1990, Qty: 0.01, Fee: 0.0199, OrderID: "sim-1", TS: now.Add(-16 * time.Minute)},
		}
		decisionRows = []store.DecisionRecord{
			{ID: 2, TS: now.Add(-2 * time.Minute), Action: "stop_bot", Summary: "Pause overlay bot", Rationale: "volatility rising; keep risk low", Agent: "webdemo-agent", Session: "demo-1"},
			{ID: 1, TS: now.Add(-17 * time.Minute), Action: "start_bot", Summary: "Start grid on ETHUSDT", Rationale: "forecast=range; news=neutral", Agent: "webdemo-agent", Session: "demo-1"},
		}
		actionRows = []store.AgentAction{
			{ID: 3, TS: now.Add(-2 * time.Minute).Add(time.Second), Agent: "webdemo-agent", Session: "demo-1", DecisionID: 2, Tool: "stop_bot", Args: `{"id":"bot-3"}`, Result: "stopped bot-3", DurationMS: 18, Mutating: true},
			{ID: 2, TS: now.Add(-17 * time.Minute).Add(2 * time.Second), Agent: "webdemo-agent", Session: "demo-1", DecisionID: 1, Tool: "start_bot", Args: `{"symbol":"ETHUSDT","strategy":"grid"}`, Result: "started bot bot-1", DurationMS: 12, Mutating: true},
			{ID: 1, TS: now.Add(-17 * time.Minute).Add(time.Second), Agent: "webdemo-agent", Session: "demo-1", DecisionID: 1, Tool: "get_budget", Args: `{}`, Result: "availableQuote=100000", DurationMS: 4, Mutating: false},
		}
		base := now.Add(-30 * time.Minute)
		equityRecords = make([]store.EquityRecord, 0, 30)
		for i := 0; i < 30; i++ {
			ts := base.Add(time.Duration(i) * time.Minute)
			net := 900 + 6*math.Sin(float64(i)*0.45) + float64(i)*0.25
			equityRecords = append(equityRecords, store.EquityRecord{
				BotID: "bot-1", TS: ts, NetWorth: net, Realized: 0.8 + float64(i)*0.05, Unrealized: net - 890,
			})
		}
	}

	apiSrv := api.New(mgr, exec.SymbolPrice(mock))
	apiSrv.SetBus(bus)
	apiSrv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	apiSrv.SetKlines(mock.GetKlines)
	chatSvc := chat.NewService(&demoChatBackend{})
	chatSvc.SetRunSaver(func([]chat.Run) error { return nil })
	apiSrv.SetChat(chatSvc)
	apiSrv.SetTracker(tracker)
	apiSrv.SetForwardRegistry(forwardReg)
	apiSrv.SetAudit(func(limit int) (any, error) { return auditRows, nil })
	apiSrv.SetTrades(func(string, int) (any, error) { return tradeRows, nil })
	apiSrv.SetEquityTotals(func(int) (any, error) { return equityRows, nil })
	apiSrv.SetDecisions(func(int) (any, error) { return decisionRows, nil })
	apiSrv.SetAgentActions(func(int64, int) (any, error) { return actionRows, nil })
	autoEngine := automation.NewEngine(mgr, func(ctx context.Context, symbol string) (automation.MarketSnapshot, error) {
		return automation.MarketSnapshot{Symbol: symbol, Price: 2000, ATR: 20, Volatility: 0.4, TrendPct: 1.2, RangePct: 2.0, Regime: forecast.RegimeRange}, nil
	})
	apiSrv.SetAutomation(autoEngine)

	mgr.SyncOnce(context.Background())
	pfNow := time.Now().UTC()
	pf := portfolio.NewService()
	pf.SetMode("testnet")
	pf.SetNow(func() time.Time { return pfNow })
	pf.SetSaveSnapshot(func(store.PortfolioEquity) error { return nil })
	pf.SetSaveBaseline(func(portfolio.Baseline) error { return nil })
	currentSnap := portfolio.FromGlobalEquity(mgr.Status().GlobalEquity, pfNow)
	baseEquity := currentSnap.Total - 1500
	if baseEquity <= 0 {
		baseEquity = currentSnap.Total * 0.99
	}
	base := portfolio.Baseline{
		StartedAt: pfNow.Add(-7 * 24 * time.Hour), Equity: baseEquity,
		Quote: baseEquity * 0.55, BaseValue: baseEquity * 0.45,
		Source: portfolio.SourceAuto, Actor: "system", SetAt: pfNow.Add(-7 * 24 * time.Hour), Mode: "testnet",
	}
	if raw, err := json.Marshal(base); err == nil {
		_ = pf.LoadBaselineJSON(string(raw))
	}
	pfHist := make([]store.PortfolioEquity, 0, 29)
	for i := 0; i <= 28; i++ {
		ts := base.StartedAt.Add(time.Duration(i) * 6 * time.Hour)
		if ts.After(pfNow) {
			ts = pfNow
		}
		frac := float64(i) / 28
		val := baseEquity + (currentSnap.Total-baseEquity)*frac + 35*math.Sin(float64(i)*0.9)
		pfHist = append(pfHist, store.PortfolioEquity{
			TS: ts, Total: val, Quote: val * 0.55, BaseValue: val * 0.45, Priced: true,
		})
	}
	pf.SetHistory(func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error) {
		out := make([]store.PortfolioEquity, 0, len(pfHist))
		for _, h := range pfHist {
			if !from.IsZero() && h.TS.Before(from) {
				continue
			}
			if !to.IsZero() && h.TS.After(to) {
				continue
			}
			out = append(out, h)
		}
		return out, nil
	})
	pf.SetTrading(func(from, to time.Time) (portfolio.Trading, error) {
		trs := make([]store.TradeRecord, 0, len(tradeRows))
		for _, tr := range tradeRows {
			if !from.IsZero() && tr.TS.Before(from) {
				continue
			}
			if !to.IsZero() && tr.TS.After(to) {
				continue
			}
			trs = append(trs, tr)
		}
		runs := []store.BotRecord{{ID: "bot-1", RunID: "run-bot-1", Symbol: "ETHUSDT", Strategy: "grid"}}
		rep := analytics.Compute(trs, runs, "portfolio", from, to)
		t := rep.Totals
		return portfolio.Trading{
			Trades: t.Trades, Buys: t.Buys, Sells: t.Sells, Winners: t.Winners, Losers: t.Losers,
			WinRate: t.WinRate, Fees: t.Fees, Volume: t.Volume,
			RealizedGross: t.RealizedGross, RealizedNet: t.RealizedNet,
		}, nil
	})
	_ = pf.Record(currentSnap)
	apiSrv.SetPortfolio(pf)

	watchLog := watch.NewLog(200)
	watchLog.SetSaver(func([]watch.LogEntry) error { return nil })
	watchEng := watch.NewEngine(func(_ context.Context, symbol string) (watch.Snapshot, error) {
		return watch.Snapshot{
			Symbol: symbol, Price: 2000, ATR: 20, Volatility: 0.4, TrendPct: 1.2, RangePct: 2.0,
			VolPercentile: 0.5, Regime: forecast.RegimeRange,
		}, nil
	})
	watchEng.SetLog(watchLog)
	watchEng.SetBotAlive(func(id string) bool { _, ok := mgr.Get(id); return ok })
	watchEng.SetStartFunc(func(ctx context.Context, p watch.Plan, price float64) (string, string, error) {
		id, err := mgr.Start(ctx, manager.StartRequest{
			Symbol: p.Symbol, Strategy: p.Strategy, Params: p.Params,
			BudgetQuote: p.BudgetQuote, BudgetBase: p.BudgetBase, Interval: 15 * time.Second, StartPrice: price,
		})
		if err != nil {
			return "", "", err
		}
		runID := ""
		if rec, ok := mgr.Get(id); ok {
			runID = rec.RunID
		}
		return id, runID, nil
	})
	demoRunInfo := func(r chat.Run) watch.ReviewRunInfo {
		info := watch.ReviewRunInfo{RunID: r.ID, Model: r.ModelName, SessionID: r.SessionID, StartedAt: r.StartedAt}
		if r.Model != nil {
			info.ModelID, info.ProviderID, info.Variant = r.Model.ID, r.Model.ProviderID, r.Model.Variant
		}
		if info.Model == "" {
			info.Model = r.ModelLabel()
		}
		return info
	}
	reviewSched := watch.NewScheduler(func(ctx context.Context, req watch.ReviewRequest) (watch.ReviewResponse, error) {
		var sb strings.Builder
		run, err := chatSvc.Run(ctx, chat.RunRequest{
			Source: req.Source, Trigger: req.Trigger, PlanIDs: req.PlanIDs, Text: req.Prompt,
			Emit: func(ev chat.Event) {
				if ev.Type == "delta" || ev.Type == "text" {
					sb.WriteString(ev.Text)
				}
			},
			OnStart: func(r chat.Run) {
				if req.OnStart != nil {
					req.OnStart(demoRunInfo(r))
				}
			},
		})
		info := demoRunInfo(run)
		resp := watch.ReviewResponse{
			Text: run.Text, Model: info.Model, ModelID: info.ModelID, ProviderID: info.ProviderID,
			Variant: info.Variant, SessionID: info.SessionID, RunID: info.RunID,
			Stopped: run.Status == chat.RunStatusStopped,
		}
		if resp.Text == "" {
			resp.Text = sb.String()
		}
		if errors.Is(err, chat.ErrInterrupted) {
			return resp, watch.ErrReviewStopped
		}
		return resp, err
	}, func() []string { return watchEng.Summary() })
	reviewSched.SetContext(func() string {
		return fmt.Sprintf("mode=testnet halted=%t bots=%d availableQuote=%.2f", mgr.Halted(), len(mgr.List()), mgr.AvailableQuote())
	})
	reviewSched.SetLog(watchLog)
	reviewSched.SetSaver(func(watch.ReviewSnapshot) error { return nil })
	watchEng.SetSaver(func([]watch.Plan) error { return nil })
	watchEng.SetOnReady(func(p watch.Plan) { reviewSched.NotifyReady(p) })
	if _, err := watchEng.CreatePlan(context.Background(), watch.Plan{
		Symbol: "ETHUSDT", Strategy: "grid", BudgetQuote: 300, BudgetBase: 0.1,
		Params: map[string]any{"priceRange": 60, "gridSize": 12, "tradeAmount": 0.01},
		Conditions: watch.Conditions{
			Regime: []string{forecast.RegimeRange}, MinATR: 5, ConfirmChecks: 3,
		},
		ApprovalMode: watch.ApprovalAgentReview,
		Reason:       "Waiting for calm range conditions before starting the grid.",
	}, "system"); err != nil {
		fmt.Printf("seed watch plan failed: %v\n", err)
	}
	apiSrv.SetWatchEngine(watchEng)
	apiSrv.SetReviewScheduler(reviewSched)
	apiSrv.SetWatchLog(watchLog)
	go reviewSched.Start(context.Background())
	apiSrv.SetAnalytics(func(_ context.Context, period string, from, to time.Time) (analytics.Report, error) {
		return analytics.Compute(tradeRows, []store.BotRecord{{ID: "bot-1", RunID: "run-bot-1", Symbol: "ETHUSDT", Strategy: "grid"}}, period, from, to), nil
	})
	apiSrv.SetReconcile(func(context.Context) (api.Reconcile, error) {
		return api.Reconcile{QuoteExpected: 100000, QuoteActual: 100000, BaseExpected: 100, BaseActual: 100}, nil
	})
	apiSrv.SetBalances(func(ctx context.Context) ([]api.AccountBalance, error) {
		acc, err := mock.GetAccount(ctx)
		if err != nil {
			return nil, err
		}
		out := []api.AccountBalance{}
		for asset, b := range acc {
			if b == nil || (b.Free+b.Locked <= 0 && asset != "USDT" && asset != "ETH" && asset != "BTC") {
				continue
			}
			role := "untracked"
			if asset == "USDT" {
				role = "quote"
			} else if asset == "ETH" || asset == "BTC" {
				role = "base"
			}
			out = append(out, api.AccountBalance{Asset: asset, Free: b.Free, Locked: b.Locked, Total: b.Free + b.Locked, Role: role, Configured: role != "untracked", Tracked: role != "untracked"})
		}
		return out, nil
	})
	if len(equityRecords) > 0 {
		apiSrv.SetEquity(func(botID string, limit int) (any, error) {
			out := make([]store.EquityRecord, 0, len(equityRecords))
			for _, e := range equityRecords {
				if botID == "" || e.BotID == botID {
					out = append(out, e)
				}
			}
			return out, nil
		})
	}

	mgr.SetMode("testnet")
	webSrv := web.New(mgr, bus)
	webSrv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	webSrv.SetMode("testnet")
	webSrv.SetAuthEnabled(*token != "")
	webSrv.SetListenAddr(*addr)
	webSrv.SetReconcileStatus(tracker.Reconcile)
	webSrv.SetAlerts(tracker.Alerts)
	webSrv.SetForward(forwardReg.All)
	webSrv.SetAudit(func(int) ([]store.AuditRecord, error) { return auditRows, nil })
	webSrv.SetTrades(func(string, int) ([]store.TradeRecord, error) { return tradeRows, nil })
	webSrv.SetDecisions(func(int) ([]store.DecisionRecord, error) { return decisionRows, nil })
	webSrv.SetAgentActions(func(int64, int) ([]store.AgentAction, error) { return actionRows, nil })
	webSrv.SetEquityTotals(func(int) ([]store.EquityTotal, error) { return equityRows, nil })
	if len(equityRecords) > 0 {
		webSrv.SetEquity(func(botID string, limit int) (any, error) {
			out := make([]store.EquityRecord, 0, len(equityRecords))
			for _, e := range equityRecords {
				if botID == "" || e.BotID == botID {
					out = append(out, e)
				}
			}
			return out, nil
		})
	}
	webSrv.SetLogs(func(int) ([]string, error) { return []string{"INFO webdemo started", "INFO mock exchange ready"}, nil })
	webSrv.SetForecast(func(_ context.Context, symbol, _ string) (forecast.Forecast, error) {
		return forecast.Forecast{
			Symbol: symbol, LastPrice: 2000, Regime: forecast.RegimeRange, GridViable: true,
			Direction: forecast.DirectionFlat, VolForecastPct: 0.4, AbsVolForecastPct: 0.3,
			RangeForecastPct: 0.7, SuggestedPriceRange: 80, Reason: "demo forecast",
		}, nil
	})
	webSrv.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{
			Symbol: symbol, WindowHours: hours, Score: 0.1, MarketScore: 0, Label: news.LabelNeutral,
			Articles: 3, Relevant: 1, Bullish: 0, Bearish: 0, Neutral: 1,
			Headlines: []news.Headline{{Source: "Demo", Title: "Demo headline", Sentiment: 0, SentimentLabel: news.LabelNeutral, PublishedAt: time.Now().UTC()}},
		}, nil
	})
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
	webSrv.SetBacktest(func(ctx context.Context, p web.BacktestParams) (backtest.StrategySimResult, error) {
		var ks []exchange.Kline
		if p.Regime != "" {
			ks = backtest.SyntheticKlines(p.Regime, p.Limit, 100, time.Hour)
		} else {
			var err error
			ks, err = mock.GetKlines(ctx, p.Symbol, p.Interval, p.Limit)
			if err != nil {
				return backtest.StrategySimResult{}, err
			}
		}
		res, err := backtest.RunStrategy(ks, backtest.StrategySimConfig{
			Strategy: p.Strategy, Symbol: p.Symbol, Params: p.Params,
			BudgetQuote: p.BudgetQuote, BudgetBase: p.BudgetBase, FeeRate: p.Fee,
		})
		res.BarInterval = p.Interval
		return res, err
	})

	root := http.NewServeMux()
	apiSrv.Register(root)
	apiSrv.Mount(root, "/api")
	webSrv.Register(root)

	fmt.Printf("webdemo listening on %s\n", *addr)
	if err := http.ListenAndServe(*addr, api.RequireToken(root, *token)); err != nil {
		fmt.Printf("webdemo error: %v\n", err)
	}
}

// richDemoKlines builds deterministic oscillating candles for screenshots.
func richDemoKlines(n int) []exchange.Kline {
	out := make([]exchange.Kline, 0, n)
	start := time.Now().UTC().Truncate(5 * time.Minute).Add(-time.Duration(n) * 5 * time.Minute)
	prev := 2000.0
	for i := 0; i < n; i++ {
		closeP := 2000 + 26*math.Sin(float64(i)*0.21) + 9*math.Sin(float64(i)*0.065) + float64(i)*0.015
		openP := prev
		high := math.Max(openP, closeP) + 3 + 2*math.Abs(math.Sin(float64(i)*0.7))
		low := math.Min(openP, closeP) - 3 - 2*math.Abs(math.Cos(float64(i)*0.5))
		out = append(out, exchange.Kline{
			OpenTime: start.Add(time.Duration(i) * 5 * time.Minute),
			Open:     openP, High: high, Low: low, Close: closeP, Volume: 120 + 40*math.Abs(math.Sin(float64(i)*0.3)),
		})
		prev = closeP
	}
	return out
}
