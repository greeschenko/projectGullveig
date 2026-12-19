package mcpbridge

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/api"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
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

func fixedMarket(context.Context) (strategy.Market, error) {
	return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
}

func newDaemon(t *testing.T) (*Client, *events.Bus, *manager.Manager) {
	t.Helper()
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return testStrategy{}, nil },
	)
	bus := events.NewBus(20)
	srv := api.New(mgr, nil)
	srv.SetBus(bus)
	srv.SetSymbols([]string{"ETHUSDT", "BTCUSDT"})
	srv.SetKlines(func(context.Context, string, string, int) ([]exchange.Kline, error) {
		return []exchange.Kline{
			{High: 110, Low: 90, Close: 100, Volume: 1},
			{High: 112, Low: 98, Close: 105, Volume: 1},
			{High: 115, Low: 100, Close: 110, Volume: 1},
		}, nil
	})
	srv.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{Symbol: symbol, WindowHours: hours, Score: 0.25, MarketScore: -0.1, Label: news.LabelBullish, Articles: 3, Relevant: 2}, nil
	})
	srv.SetReconcile(func(context.Context) (api.Reconcile, error) {
		return api.Reconcile{QuoteExpected: 100, QuoteActual: 100, BaseExpected: 1, BaseActual: 1}, nil
	})
	srv.SetAudit(func(int) (any, error) { return []map[string]any{{"action": "bot.started"}}, nil })
	srv.SetTrades(func(string, int) (any, error) { return []map[string]any{{"symbol": "ETHUSDT"}}, nil })
	srv.SetEquityTotals(func(int) (any, error) { return []map[string]any{{"NetWorth": 100.0}}, nil })
	srv.SetDecisions(func(int) (any, error) { return []map[string]any{{"summary": "start grid"}}, nil })
	srv.SetStrategies(func() any { return []map[string]any{{"name": "grid"}} })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return New(ts.URL), bus, mgr
}

func TestStartListStop(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()

	id, err := c.StartBot(ctx, StartBotParams{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100,
		IntervalSeconds: 3600, StartPrice: 2000,
	})
	if err != nil {
		t.Fatalf("StartBot failed: %v", err)
	}
	if id != "bot-1" {
		t.Fatalf("id = %q, want bot-1", id)
	}

	bots, err := c.ListBots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].Symbol != "ETHUSDT" {
		t.Fatalf("unexpected bots: %+v", bots)
	}

	got, err := c.GetBot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id {
		t.Fatalf("GetBot id = %q", got.ID)
	}

	if err := c.StopBot(ctx, id); err != nil {
		t.Fatalf("StopBot failed: %v", err)
	}
	bots, _ = c.ListBots(ctx)
	if len(bots) != 0 {
		t.Fatal("expected no bots after stop")
	}
}

func TestMarketForecastAndNewsSentiment(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()

	fc, err := c.MarketForecast(ctx, "ETHUSDT", "1h", 200, 0.001, 20)
	if err != nil {
		t.Fatalf("MarketForecast: %v", err)
	}
	if fc.Symbol != "ETHUSDT" || fc.Reason == "" {
		t.Fatalf("unexpected forecast: %+v", fc)
	}

	sum, err := c.NewsSentiment(ctx, "ETHUSDT", 12)
	if err != nil {
		t.Fatalf("NewsSentiment: %v", err)
	}
	if sum.Symbol != "ETHUSDT" || sum.WindowHours != 12 || sum.Score != 0.25 || sum.Label != news.LabelBullish {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}

func TestAgentTracingClientAndToken(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return testStrategy{}, nil },
	)
	srv := api.New(mgr, nil)
	var next int64
	srv.SetDecisionSaver(func(summary, rationale, action, agent, session string) (int64, error) {
		next++
		return next, nil
	})
	var got []api.AgentActionInput
	srv.SetAgentActionSaver(func(in api.AgentActionInput) (int64, error) {
		got = append(got, in)
		return int64(len(got)), nil
	})
	srv.SetAgentActions(func(decisionID int64, limit int) (any, error) { return got, nil })
	ts := httptest.NewServer(api.RequireToken(srv.Handler(), "tok"))
	t.Cleanup(ts.Close)

	// No token -> unauthorized.
	noTok := New(ts.URL)
	if _, err := noTok.ReportDecisionID(context.Background(), "s", "r", "start_bot", "a", "sess"); err == nil {
		t.Fatal("expected unauthorized without token")
	}
	c := New(ts.URL)
	c.SetToken("tok")
	id, err := c.ReportDecisionID(context.Background(), "s", "r", "start_bot", "a", "sess")
	if err != nil || id != 1 {
		t.Fatalf("ReportDecisionID id=%d err=%v", id, err)
	}
	aid, err := c.RecordAgentAction(context.Background(), AgentActionInput{
		Agent: "a", Session: "sess", DecisionID: id, Tool: "start_bot", Mutating: true,
	})
	if err != nil || aid != 1 {
		t.Fatalf("RecordAgentAction id=%d err=%v", aid, err)
	}
	if len(got) != 1 || got[0].DecisionID != 1 || got[0].Tool != "start_bot" {
		t.Fatalf("actions = %+v", got)
	}
	res, err := c.AgentActions(context.Background(), 1, 10)
	if err != nil || res["actions"] == nil {
		t.Fatalf("AgentActions: %v %v", res, err)
	}
	ctx := WithDecisionID(context.Background(), 42)
	if DecisionIDFromContext(ctx) != 42 || DecisionIDFromContext(context.Background()) != 0 {
		t.Fatal("decision context helpers failed")
	}
}

func TestObservabilityClientMethods(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()
	if st, err := c.Status(ctx); err != nil || st["risk"] == nil {
		t.Fatalf("Status: %v %v", st, err)
	}
	if r, err := c.Reconcile(ctx); err != nil || r["quoteExpected"] == nil {
		t.Fatalf("Reconcile: %v %v", r, err)
	}
	if r, err := c.Audit(ctx, 5); err != nil || r["audit"] == nil {
		t.Fatalf("Audit: %v %v", r, err)
	}
	if r, err := c.Trades(ctx, "bot-1", 5); err != nil || r["trades"] == nil {
		t.Fatalf("Trades: %v %v", r, err)
	}
	if r, err := c.EquityTotals(ctx, 5); err != nil || r["equity"] == nil {
		t.Fatalf("EquityTotals: %v %v", r, err)
	}
	if r, err := c.Decisions(ctx, 5); err != nil || r["decisions"] == nil {
		t.Fatalf("Decisions: %v %v", r, err)
	}
	if r, err := c.Strategies(ctx); err != nil || r["strategies"] == nil {
		t.Fatalf("Strategies: %v %v", r, err)
	}
	if _, err := c.BotEquity(ctx, "bot-1", 5); err == nil {
		// equity callback not wired in test daemon; 501 expected -> error is fine
	}
}

func TestBudget(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()
	_, err := c.StartBot(ctx, StartBotParams{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 300, BudgetBase: 2, StartPrice: 2000, IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Budget(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b.ReservedQuote != 300 || b.ReservedBase != 2 {
		t.Fatalf("unexpected budget: %+v", b)
	}
}

func TestEmergencyStop(t *testing.T) {
	c, _, mgr := newDaemon(t)
	ctx := context.Background()
	_, _ = c.StartBot(ctx, StartBotParams{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, StartPrice: 2000, IntervalSeconds: 3600})
	if err := c.EmergencyStop(ctx); err != nil {
		t.Fatal(err)
	}
	if len(mgr.List()) != 0 {
		t.Fatal("all bots should be stopped")
	}
}

func TestReportDecisionPublishesEvent(t *testing.T) {
	c, bus, _ := newDaemon(t)
	ch, unsub := bus.Subscribe()
	defer unsub()

	if err := c.ReportDecision(context.Background(), "start grid", "low volatility", "start_bot"); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(time.Second)
	for {
		select {
		case e := <-ch:
			if e.Type == "agent.action" {
				if e.Data["summary"] != "start grid" {
					t.Errorf("summary = %v", e.Data["summary"])
				}
				return
			}
		case <-deadline:
			t.Fatal("no agent.action event received")
		}
	}
}

func TestStartBotError(t *testing.T) {
	c, _, _ := newDaemon(t)
	// over budget -> 400
	_, err := c.StartBot(context.Background(), StartBotParams{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 99999, StartPrice: 2000})
	if err == nil {
		t.Fatal("expected error for over-budget start")
	}
}

func TestSymbolsAndMarket(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()

	syms, err := c.Symbols(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(syms) != 2 {
		t.Fatalf("symbols = %v", syms)
	}

	stats, err := c.MarketStats(ctx, "ETHUSDT", "1h", 3)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Bars != 3 || stats.LastPrice != 110 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	ks, err := c.Klines(ctx, "ETHUSDT", "1h", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(ks) != 3 {
		t.Fatalf("klines len = %d", len(ks))
	}
}

func TestBacktest(t *testing.T) {
	c, _, _ := newDaemon(t)
	res, err := c.Backtest(context.Background(), BacktestParams{
		Symbol: "ETHUSDT", PriceRange: 40, GridSize: 4, TradeAmount: 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.FinalEquity == 0 && res.RoundTrips == 0 {
		// flat-ish series may or may not trade; just ensure it decodes
	}
}

func TestUpdatePortfolioRisk(t *testing.T) {
	c, _, _ := newDaemon(t)
	ctx := context.Background()

	id, err := c.StartBot(ctx, StartBotParams{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, StartPrice: 2000, IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}

	if err := c.UpdateBot(ctx, id, map[string]any{"priceRange": 50.0}, 2000); err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}

	p, err := c.Portfolio(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p.Bots != 1 {
		t.Fatalf("portfolio bots = %d", p.Bots)
	}

	if err := c.SetRiskLimits(ctx, RiskLimits{MaxBots: 3, MaxPerBotBudget: 200, GlobalMaxDrawdownPct: 15}); err != nil {
		t.Fatalf("SetRiskLimits: %v", err)
	}
	l, err := c.RiskLimits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l.MaxBots != 3 || l.MaxPerBotBudget != 200 || l.GlobalMaxDrawdownPct != 15 {
		t.Fatalf("unexpected limits: %+v", l)
	}
}
