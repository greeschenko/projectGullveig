package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/mcpbridge"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/portfolio"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
	"greeschenko/projectGullveig/internal/watch"
)

type noopBroker struct{}

func (noopBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "noop", nil
}
func (noopBroker) Cancel(context.Context, string) error { return nil }
func (noopBroker) Filters() exchange.SymbolFilters      { return exchange.SymbolFilters{} }

type testStrategy struct{}

func (testStrategy) Name() string { return "test" }
func (testStrategy) Init(context.Context, strategy.Market, map[string]any, *wallet.Ledger) error {
	return nil
}
func (testStrategy) OnTick(context.Context, strategy.Market) error { return nil }
func (testStrategy) OnFill(context.Context, strategy.Fill) error   { return nil }
func (testStrategy) State() any                                    { return nil }

var testActions *[]api.AgentActionInput

func newDaemon(t *testing.T) *mcpbridge.Client {
	t.Helper()
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return testStrategy{}, nil },
	)
	srv := api.New(mgr, func(context.Context, string) (float64, error) { return 2000, nil })
	srv.SetBus(events.NewBus(10))
	srv.SetSymbols([]string{"ETHUSDT"})
	srv.SetKlines(func(context.Context, string, string, int) ([]exchange.Kline, error) {
		return []exchange.Kline{
			{High: 110, Low: 90, Close: 100},
			{High: 112, Low: 98, Close: 105},
			{High: 115, Low: 100, Close: 110},
		}, nil
	})
	srv.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{Symbol: symbol, WindowHours: hours, Score: 0.3, MarketScore: 0.05, Label: news.LabelBullish, Articles: 5, Relevant: 2}, nil
	})
	srv.SetReconcile(func(context.Context) (api.Reconcile, error) {
		return api.Reconcile{QuoteExpected: 100, QuoteActual: 100, BaseExpected: 1, BaseActual: 1}, nil
	})
	srv.SetAudit(func(int) (any, error) { return []map[string]any{{"action": "bot.started"}}, nil })
	srv.SetTrades(func(string, int) (any, error) { return []map[string]any{{"symbol": "ETHUSDT"}}, nil })
	srv.SetEquityTotals(func(int) (any, error) { return []map[string]any{{"NetWorth": 100.0}}, nil })
	srv.SetDecisions(func(int) (any, error) { return []map[string]any{{"summary": "start grid"}}, nil })
	srv.SetStrategies(func() any { return []map[string]any{{"name": "grid"}, {"name": "dca"}} })
	var nextDecision int64
	srv.SetDecisionSaver(func(summary, rationale, action, agent, session string) (int64, error) {
		nextDecision++
		return nextDecision, nil
	})
	actions := &[]api.AgentActionInput{}
	srv.SetAgentActionSaver(func(in api.AgentActionInput) (int64, error) {
		*actions = append(*actions, in)
		return int64(len(*actions)), nil
	})
	srv.SetAgentActions(func(decisionID int64, limit int) (any, error) {
		out := []api.AgentActionInput{}
		for _, a := range *actions {
			if decisionID > 0 && a.DecisionID != decisionID {
				continue
			}
			out = append(out, a)
		}
		return out, nil
	})
	watchEng := watch.NewEngine(func(_ context.Context, symbol string) (watch.Snapshot, error) {
		return watch.Snapshot{Symbol: symbol, Price: 2000, ATR: 20, Volatility: 0.004, TrendPct: 0.5, RangePct: 2, Regime: "range"}, nil
	})
	watchEng.SetStartFunc(func(ctx context.Context, p watch.Plan, price float64) (string, string, error) {
		id, err := mgr.Start(ctx, manager.StartRequest{
			Symbol: p.Symbol, Strategy: p.Strategy, Params: p.Params,
			BudgetQuote: p.BudgetQuote, BudgetBase: p.BudgetBase, Interval: time.Hour, StartPrice: price,
		})
		if err != nil {
			return "", "", err
		}
		rec, _ := mgr.Get(id)
		return id, rec.RunID, nil
	})
	reviewSched := watch.NewScheduler(func(_ context.Context, req watch.ReviewRequest) (watch.ReviewResponse, error) {
		if req.OnStart != nil {
			req.OnStart(watch.ReviewRunInfo{RunID: "cr-test", Model: "Test Model", SessionID: "s1", StartedAt: time.Now()})
		}
		return watch.ReviewResponse{Text: "Decision: wait (test)", Model: "Test Model", SessionID: "s1", RunID: "cr-test"}, nil
	}, func() []string { return watchEng.Summary() })
	srv.SetWatchEngine(watchEng)
	srv.SetReviewScheduler(reviewSched)
	pf := portfolio.NewService()
	pf.SetNow(time.Now)
	pf.SetSaveSnapshot(func(store.PortfolioEquity) error { return nil })
	pf.SetSaveBaseline(func(portfolio.Baseline) error { return nil })
	pf.SetHistory(func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error) {
		return []store.PortfolioEquity{
			{TS: time.Now().Add(-24 * time.Hour), Total: 1000, Quote: 600, BaseValue: 400, Priced: true},
			{TS: time.Now(), Total: 1100, Quote: 650, BaseValue: 450, Priced: true},
		}, nil
	})
	pf.SetTrading(func(from, to time.Time) (portfolio.Trading, error) {
		return portfolio.Trading{Trades: 2, Fees: 0.5}, nil
	})
	_, _ = pf.SetBaseline(1000, time.Now().Add(-24*time.Hour), "test", "user")
	_ = pf.Record(portfolio.Snapshot{Time: time.Now(), Total: 1100, Quote: 650, BaseValue: 450, Priced: true})
	srv.SetPortfolio(pf)

	testActions = actions
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return mcpbridge.New(ts.URL)
}

func newClient(t *testing.T, cl *mcpbridge.Client) *mcpclient.Client {
	t.Helper()
	ic, err := mcpclient.NewInProcessClient(New(cl))
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ic.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "1.0.0"}
	if _, err := ic.Initialize(ctx, init); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	t.Cleanup(func() { _ = ic.Close() })
	return ic
}

func TestMCPToolsListed(t *testing.T) {
	cl := newDaemon(t)
	ic := newClient(t, cl)
	ctx := context.Background()

	res, err := ic.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	want := []string{
		"start_bot", "stop_bot", "recenter_bot", "resume_trading", "clear_halt", "get_balances", "flatten_bot", "close_positions", "emergency_flatten", "allocate_base", "get_automation_rules", "set_automation_rules", "evaluate_automation", "get_automation_results", "get_portfolio_analytics", "list_strategy_templates", "set_strategy_templates", "apply_template", "delete_template", "list_bots", "get_bot_status", "get_bot_ticks", "get_budget",
		"emergency_stop", "report_decision", "list_symbols", "get_market_stats",
		"get_klines", "backtest_grid", "backtest_strategy", "update_bot_params", "get_portfolio",
		"get_risk_limits", "set_risk_limits", "suggest_grid",
		"get_market_forecast", "get_news_sentiment",
		"get_status", "get_reconcile", "get_audit", "get_trades", "get_equity", "get_decisions",
		"get_agent_actions", "list_strategies",
		"list_watch_plans", "create_watch_plan", "update_watch_plan", "cancel_watch_plan", "start_watch_plan",
		"get_agent_review_status", "set_agent_review_settings", "run_agent_review", "stop_agent_analysis",
		"get_portfolio_stats", "set_portfolio_baseline",
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	for _, w := range want {
		if !names[w] {
			t.Errorf("missing tool %q", w)
		}
	}
}

func TestMCPToolCalls(t *testing.T) {
	cl := newDaemon(t)
	ic := newClient(t, cl)
	ctx := context.Background()

	// report_decision -> returns decision id
	r, err := ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "report_decision",
		Arguments: map[string]any{"summary": "hello", "action": "none"},
	}})
	if err != nil {
		t.Fatalf("report_decision: %v", err)
	}
	if len(r.Content) == 0 {
		t.Fatal("report_decision returned no content")
	}
	if txt := contentText(r.Content); !strings.Contains(txt, `"id": 1`) {
		t.Fatalf("report_decision should return id 1: %s", txt)
	}

	// start_bot
	r, err = ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "start_bot",
		Arguments: map[string]any{
			"symbol": "ETHUSDT", "strategy": "test",
			"budgetQuote": 100.0, "startPrice": 2000.0, "intervalSeconds": 3600.0,
		},
	}})
	if err != nil {
		t.Fatalf("start_bot: %v", err)
	}
	if len(r.Content) == 0 {
		t.Fatal("start_bot returned no content")
	}

	// list_bots -> should include ETHUSDT
	r, err = ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "list_bots"}})
	if err != nil {
		t.Fatalf("list_bots: %v", err)
	}
	if len(r.Content) == 0 {
		t.Fatal("list_bots returned no content")
	}
	if txt := contentText(r.Content); !strings.Contains(txt, "ETHUSDT") {
		t.Fatalf("list_bots content missing symbol: %s", txt)
	}

	// get_market_forecast
	r, err = ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "get_market_forecast", Arguments: map[string]any{"symbol": "ETHUSDT"},
	}})
	if err != nil {
		t.Fatalf("get_market_forecast: %v", err)
	}
	if txt := contentText(r.Content); !strings.Contains(txt, "ETHUSDT") || !strings.Contains(txt, "regime") {
		t.Fatalf("forecast content unexpected: %s", txt)
	}

	// get_news_sentiment
	r, err = ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "get_news_sentiment", Arguments: map[string]any{"symbol": "ETHUSDT", "windowHours": 12},
	}})
	if err != nil {
		t.Fatalf("get_news_sentiment: %v", err)
	}
	if txt := contentText(r.Content); !strings.Contains(txt, "ETHUSDT") || !strings.Contains(txt, "bullish") {
		t.Fatalf("news content unexpected: %s", txt)
	}
	if testActions == nil || len(*testActions) == 0 {
		t.Fatal("expected traced agent actions")
	}
	foundLinked := false
	for _, a := range *testActions {
		if a.Tool == "start_bot" && a.DecisionID == 1 && a.Mutating && a.Agent == "mcp-agent" {
			foundLinked = true
		}
	}
	if !foundLinked {
		t.Fatalf("start_bot action not linked to decision: %+v", *testActions)
	}

	// observability tools
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"get_status", nil, "risk"},
		{"get_reconcile", nil, "quoteExpected"},
		{"get_audit", map[string]any{"limit": 5}, "bot.started"},
		{"get_trades", map[string]any{"limit": 5}, "ETHUSDT"},
		{"get_equity", map[string]any{"limit": 5}, "NetWorth"},
		{"get_decisions", map[string]any{"limit": 5}, "start grid"},
		{"get_agent_actions", map[string]any{"limit": 5}, "start_bot"},
		{"list_strategies", nil, "dca"},
	} {
		r, err := ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tc.name, Arguments: tc.args}})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if txt := contentText(r.Content); !strings.Contains(txt, tc.want) {
			t.Fatalf("%s content missing %q: %s", tc.name, tc.want, txt)
		}
	}
}

func contentText(cs []mcp.Content) string {
	var b strings.Builder
	for _, c := range cs {
		if tc, ok := c.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestWatchAndReviewMCPTools(t *testing.T) {
	cl := newDaemon(t)
	ic := newClient(t, cl)
	ctx := context.Background()

	call := func(name string, args map[string]any) string {
		t.Helper()
		r, err := ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return contentText(r.Content)
	}
	decode := func(txt string) map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal([]byte(txt), &out); err != nil {
			t.Fatalf("decode %q: %v", txt, err)
		}
		return out
	}

	created := decode(call("create_watch_plan", map[string]any{
		"symbol": "ETHUSDT", "strategy": "grid", "budgetQuote": 100.0,
		"regime": "range,low_vol", "minAtr": 5.0, "confirmChecks": 2, "expiresInHours": 2.0,
		"priceRange": 60.0, "gridSize": 12.0, "reason": "waiting for calm range",
	}))
	plan := created["plan"].(map[string]any)
	id, _ := plan["id"].(string)
	if id == "" || plan["status"] != "watching" || plan["approvalMode"] != "agent_review" {
		t.Fatalf("created plan = %v", plan)
	}
	cond := plan["conditions"].(map[string]any)
	if len(cond["regime"].([]any)) != 2 || cond["minAtr"].(float64) != 5 || cond["confirmChecks"].(float64) != 2 {
		t.Fatalf("conditions = %v", cond)
	}
	if params := plan["params"].(map[string]any); params["priceRange"].(float64) != 60 || params["gridSize"].(float64) != 12 {
		t.Fatalf("params = %v", params)
	}

	listed := call("list_watch_plans", nil)
	if !strings.Contains(listed, id) {
		t.Fatalf("list_watch_plans missing %s: %s", id, listed)
	}

	updated := decode(call("update_watch_plan", map[string]any{
		"id": id, "budgetQuote": 120.0, "reason": "updated", "regime": "range", "confirmChecks": 1,
	}))
	up := updated["plan"].(map[string]any)
	if up["budgetQuote"].(float64) != 120 || up["reason"] != "updated" {
		t.Fatalf("updated plan = %v", up)
	}

	started := decode(call("start_watch_plan", map[string]any{"id": id}))
	sp := started["plan"].(map[string]any)
	if sp["status"] != "started" || sp["botId"] == "" {
		t.Fatalf("started plan = %v", sp)
	}

	created2 := decode(call("create_watch_plan", map[string]any{"symbol": "BTCUSDT", "strategy": "dca"}))
	id2 := created2["plan"].(map[string]any)["id"].(string)
	cancelled := decode(call("cancel_watch_plan", map[string]any{"id": id2, "reason": "no longer needed"}))
	if cancelled["plan"].(map[string]any)["status"] != "cancelled" {
		t.Fatalf("cancelled plan = %v", cancelled)
	}

	st := decode(call("get_agent_review_status", nil))
	if st["settings"].(map[string]any)["intervalSeconds"].(float64) != 900 {
		t.Fatalf("review status = %v", st)
	}
	set := decode(call("set_agent_review_settings", map[string]any{"intervalSeconds": 600.0, "maxPerDay": 20.0}))
	settings := set["settings"].(map[string]any)
	if settings["intervalSeconds"].(float64) != 600 || settings["maxPerDay"].(float64) != 20 {
		t.Fatalf("updated review settings = %v", settings)
	}
	run := decode(call("run_agent_review", nil))
	if run["status"] != "started" {
		t.Fatalf("run_agent_review = %v", run)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st = decode(call("get_agent_review_status", nil))
		if st["lastStatus"] == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st["lastStatus"] != "done" || st["lastTrigger"] != "manual" {
		t.Fatalf("manual review did not finish: %v", st)
	}
}

func TestPortfolioStatsMCPTools(t *testing.T) {
	cl := newDaemon(t)
	ic := newClient(t, cl)
	ctx := context.Background()
	call := func(name string, args map[string]any) string {
		t.Helper()
		r, err := ic.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return contentText(r.Content)
	}
	stats := call("get_portfolio_stats", map[string]any{"period": "all"})
	if !strings.Contains(stats, `"hasBaseline": true`) || !strings.Contains(stats, `"totalPnl": 100`) {
		t.Fatalf("get_portfolio_stats = %s", stats)
	}
	set := call("set_portfolio_baseline", map[string]any{"equity": 900.0, "note": "manual"})
	if !strings.Contains(set, `"equity": 900`) || !strings.Contains(set, `"source": "manual"`) {
		t.Fatalf("set_portfolio_baseline = %s", set)
	}
	// Verify mutation got traced.
	found := false
	for _, a := range *testActions {
		if a.Tool == "set_portfolio_baseline" && a.Mutating {
			found = true
		}
	}
	if !found {
		t.Fatalf("set_portfolio_baseline not traced as mutating: %+v", *testActions)
	}
}
