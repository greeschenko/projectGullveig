package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/analytics"
	"greeschenko/projectGullveig/internal/automation"
	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/templates"
	"greeschenko/projectGullveig/internal/watch"
)

type recenterStrat struct {
	testStrategy
	recentered float64
}

func (r *recenterStrat) Recenter(_ context.Context, price float64) error {
	r.recentered = price
	return nil
}

func TestRecenterEndpoint(t *testing.T) {
	strat := &recenterStrat{}
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/bots", map[string]any{
		"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0,
		"intervalSeconds": 3600.0, "startPrice": 2000.0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	id, _ := out["id"].(string)
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/bots/"+id+"/recenter", map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "recentered" {
		t.Fatalf("recenter: %d %v", resp.StatusCode, out)
	}
	if strat.recentered != 2000 {
		t.Fatalf("recentered price = %v, want 2000", strat.recentered)
	}
	resp, _ = doJSON(t, http.MethodPost, ts.URL+"/bots/missing/recenter", map[string]any{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing bot status = %d", resp.StatusCode)
	}
}

func TestExportCSVEndpoints(t *testing.T) {
	srv := New(testMgr(), nil)
	srv.SetTrades(func(string, int) (any, error) {
		return []map[string]any{{"BotID": "bot-1", "Symbol": "ETHUSDT", "Side": "BUY", "Price": 1990.0}}, nil
	})
	srv.SetAudit(func(int) (any, error) {
		return []map[string]any{{"Actor": "system", "Action": "grid.shifted"}}, nil
	})
	srv.SetDecisions(func(int) (any, error) {
		return []map[string]any{{"Action": "start_bot", "Summary": "Start grid"}}, nil
	})
	srv.SetEquityTotals(func(int) (any, error) {
		return []map[string]any{{"Bucket": "2026-12-20T00:00", "NetWorth": 1000.0}}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	for _, tc := range []struct{ path, want string }{
		{"/export/trades.csv", "BotID,Price,Side,Symbol"},
		{"/export/audit.csv", "Action,Actor"},
		{"/export/decisions.csv", "Action,Summary"},
		{"/export/equity.csv", "Bucket,NetWorth"},
	} {
		resp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), tc.want) {
			t.Fatalf("%s: status=%d body=%q", tc.path, resp.StatusCode, string(body))
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
			t.Fatalf("%s missing attachment header: %q", tc.path, cd)
		}
	}
}

func TestBudgetReportsBaseBalances(t *testing.T) {
	mgr := manager.NewWithBaseAssets(1000, map[string]float64{"ETH": 1.5, "BTC": 0.2},
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) { return strategy.Market{Price: 2000}, nil }
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := doJSON(t, http.MethodGet, ts.URL+"/budget", nil)
	rows, _ := out["baseBalances"].([]any)
	if len(rows) != 2 {
		t.Fatalf("baseBalances = %v", out["baseBalances"])
	}
	if rb, _ := out["reservedBases"].(map[string]any); rb == nil {
		t.Fatalf("missing reservedBases: %v", out)
	}
}

type resetChatBackend struct {
	fakeChatBackend
	resetCount int
}

func (r *resetChatBackend) ResetSession(context.Context) (*chat.Session, error) {
	r.resetCount++
	return &chat.Session{ID: "s2"}, nil
}

func TestChatResetEndpoint(t *testing.T) {
	be2 := &resetChatBackend{}
	be2.status = chat.Status{Available: true, SessionID: "s1"}
	srv := New(testMgr(), nil)
	srv.SetChat(chat.NewService(be2))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/chat/reset", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d out=%v", resp.StatusCode, out)
	}
	if be2.resetCount != 1 {
		t.Fatalf("resetCount = %d", be2.resetCount)
	}
}

func TestStrategyTemplatesLifecycle(t *testing.T) {
	mgr := testMgr()
	srv := New(mgr, nil)
	srv.SetTemplates(nil, func([]templates.Template) error { return nil })
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body := map[string]any{"templates": []map[string]any{{
		"name": "eth-grid", "strategy": "test", "symbol": "ETHUSDT",
		"params": map[string]any{"priceRange": 50.0}, "budgetQuote": 100.0,
	}}}
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/templates", strings.NewReader(mustJSON(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put templates status = %d", resp.StatusCode)
	}
	resp, out := doJSON(t, http.MethodGet, ts.URL+"/templates", nil)
	if resp.StatusCode != http.StatusOK || len(out["templates"].([]any)) != 1 {
		t.Fatalf("templates = %v", out)
	}
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/templates/eth-grid/apply", map[string]any{"startPrice": 2000.0})
	if resp.StatusCode != http.StatusCreated || out["id"] == nil {
		t.Fatalf("apply template = %d %v", resp.StatusCode, out)
	}
	if len(mgr.List()) != 1 {
		t.Fatalf("expected started bot, got %d", len(mgr.List()))
	}
	resp, _ = doJSON(t, http.MethodDelete, ts.URL+"/templates/eth-grid", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete template status = %d", resp.StatusCode)
	}
}

func TestAnalyticsAlertsAutomationEndpoints(t *testing.T) {
	mgr := testMgr()
	mgr.SetSymbols([]string{"ETHUSDT"})
	srv := New(mgr, nil)
	srv.SetAnalytics(func(_ context.Context, period string, from, to time.Time) (analytics.Report, error) {
		return analytics.Report{Period: period, Totals: analytics.Aggregate{Key: "total", Trades: 3, Fees: 0.3}}, nil
	})
	tr := observability.NewTracker()
	srv.SetTracker(tr)
	tr.Raise(observability.Alert{Severity: observability.SeverityWarning, Type: "reconcile_drift", Message: "drift", Details: map[string]any{"asset": "SOL"}})
	eng := automation.NewEngine(mgr, func(_ context.Context, symbol string) (automation.MarketSnapshot, error) {
		return automation.MarketSnapshot{Symbol: symbol, ATR: 5, Regime: "low_vol"}, nil
	})
	srv.SetAutomation(eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, out := doJSON(t, http.MethodGet, ts.URL+"/analytics/portfolio?period=week", nil)
	if out["period"] != "week" || out["totals"] == nil {
		t.Fatalf("analytics = %v", out)
	}
	_, out = doJSON(t, http.MethodGet, ts.URL+"/alerts", nil)
	alerts := out["alerts"].([]any)
	if len(alerts) != 1 {
		t.Fatalf("alerts = %v", out)
	}
	alert := alerts[0].(map[string]any)
	id := int(alert["id"].(float64))
	if alert["details"] == nil {
		t.Fatalf("alert missing details: %v", alert)
	}
	resp, _ := doJSON(t, http.MethodPost, ts.URL+"/alerts/"+strconv.Itoa(id)+"/ack", map[string]any{"actor": "op", "note": "known"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ack status = %d", resp.StatusCode)
	}
	a, _ := tr.Alert(int64(id))
	if !a.Acknowledged || a.AckBy != "op" || a.Note != "known" {
		t.Fatalf("acked alert = %+v", a)
	}
	resp, _ = doJSON(t, http.MethodPost, ts.URL+"/alerts/"+strconv.Itoa(id)+"/ignore", map[string]any{"actor": "op", "until": time.Now().Add(time.Hour).Format(time.RFC3339)})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ignore status = %d", resp.StatusCode)
	}
	resp, out = doJSON(t, http.MethodPut, ts.URL+"/automation/rules", map[string]any{"rules": []map[string]any{
		{"id": "r1", "regime": "low_vol", "action": "halt", "dryRun": true},
	}})
	if resp.StatusCode != http.StatusOK || len(out["rules"].([]any)) != 1 {
		t.Fatalf("put automation rules = %d %v", resp.StatusCode, out)
	}
	_, out = doJSON(t, http.MethodPost, ts.URL+"/automation/evaluate", map[string]any{})
	if out["results"] == nil {
		t.Fatalf("evaluate automation = %v", out)
	}
	resp, _ = doJSON(t, http.MethodPut, ts.URL+"/automation/rules", map[string]any{"rules": []map[string]any{{"id": "bad", "action": "nope"}}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid automation action status = %d", resp.StatusCode)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestWatchPlanAndAgentReviewEndpoints(t *testing.T) {
	mgr := testMgr()
	eng := watch.NewEngine(func(context.Context, string) (watch.Snapshot, error) {
		return watch.Snapshot{Symbol: "ETHUSDT", Price: 2000, ATR: 15, Volatility: 0.004, Regime: "range"}, nil
	})
	eng.SetStartFunc(func(ctx context.Context, p watch.Plan, price float64) (string, string, error) {
		id, err := mgr.Start(ctx, manager.StartRequest{
			Symbol: p.Symbol, Strategy: p.Strategy, Params: p.Params,
			BudgetQuote: p.BudgetQuote, BudgetBase: p.BudgetBase,
			Interval: time.Hour, StartPrice: price,
		})
		if err != nil {
			return "", "", err
		}
		rec, _ := mgr.Get(id)
		return id, rec.RunID, nil
	})
	wlog := watch.NewLog(100)
	eng.SetLog(wlog)
	sched := watch.NewScheduler(func(_ context.Context, req watch.ReviewRequest) (watch.ReviewResponse, error) {
		if req.OnStart != nil {
			req.OnStart(watch.ReviewRunInfo{RunID: "cr-test", Model: "Test Model", ModelID: "m1", ProviderID: "p1", SessionID: "s1", StartedAt: time.Now()})
		}
		return watch.ReviewResponse{Text: "Decision: wait; watch plan updated", Model: "Test Model", ModelID: "m1", ProviderID: "p1", SessionID: "s1", RunID: "cr-test"}, nil
	}, func() []string { return eng.Summary() })
	sched.SetNow(time.Now)
	sched.SetLog(wlog)
	srv := New(mgr, nil)
	srv.SetWatchEngine(eng)
	srv.SetReviewScheduler(sched)
	srv.SetWatchLog(wlog)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, out := doJSON(t, http.MethodPost, ts.URL+"/watch-plans", map[string]any{
		"symbol": "ethusdt", "strategy": "test", "budgetQuote": 100.0,
		"conditions": map[string]any{"regime": []string{"range"}, "confirmChecks": 1},
		"reason":     "waiting for range",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan = %d %v", resp.StatusCode, out)
	}
	plan, _ := out["plan"].(map[string]any)
	id, _ := plan["id"].(string)
	if id == "" || plan["status"] != "watching" {
		t.Fatalf("plan = %v", plan)
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch-plans", nil)
	if resp.StatusCode != http.StatusOK || len(out["plans"].([]any)) != 1 {
		t.Fatalf("list plans = %d %v", resp.StatusCode, out)
	}
	resp, out = doJSON(t, http.MethodPatch, ts.URL+"/watch-plans/"+id, map[string]any{
		"budgetQuote": 150.0, "reason": "slightly larger budget",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch plan = %d %v", resp.StatusCode, out)
	}
	if p := out["plan"].(map[string]any); p["budgetQuote"] != 150.0 || p["reason"] != "slightly larger budget" {
		t.Fatalf("patched plan = %v", p)
	}

	eng.Evaluate(context.Background())
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch-plans/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get plan = %d %v", resp.StatusCode, out)
	}
	if p := out["plan"].(map[string]any); p["status"] != "ready" {
		t.Fatalf("expected ready plan, got %v", p)
	}
	if results, _ := out["results"].([]any); len(results) == 0 {
		t.Fatalf("missing plan results: %v", out)
	}

	resp, out = doJSON(t, http.MethodPost, ts.URL+"/watch-plans/"+id+"/start", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start plan = %d %v", resp.StatusCode, out)
	}
	if p := out["plan"].(map[string]any); p["status"] != "started" || p["botId"] == "" {
		t.Fatalf("started plan = %v", p)
	}
	// A started plan is dismissible without 409; the running bot is untouched.
	resp, out = doJSON(t, http.MethodDelete, ts.URL+"/watch-plans/"+id, map[string]any{"reason": "done with tile"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dismiss started plan status = %d %v", resp.StatusCode, out)
	}
	if p := out["plan"].(map[string]any); p["dismissedAt"] == nil || p["status"] != "started" {
		t.Fatalf("dismissed started plan = %v", p)
	}
	if _, ok := mgr.Get("bot-1"); !ok {
		t.Fatal("dismissing a plan must not stop its bot")
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch-plans", nil)
	if resp.StatusCode != http.StatusOK || len(out["plans"].([]any)) != 0 {
		t.Fatalf("default list should hide dismissed plans: %d %v", resp.StatusCode, out)
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch-plans?includeDismissed=1", nil)
	if resp.StatusCode != http.StatusOK || len(out["plans"].([]any)) != 1 {
		t.Fatalf("includeDismissed list = %d %v", resp.StatusCode, out)
	}

	// A second plan can be cancelled/dismissed; unknown ids are 404.
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/watch-plans", map[string]any{"symbol": "BTCUSDT", "strategy": "test"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create second plan = %d %v", resp.StatusCode, out)
	}
	id2 := out["plan"].(map[string]any)["id"].(string)
	resp, out = doJSON(t, http.MethodDelete, ts.URL+"/watch-plans/"+id2, map[string]any{"reason": "changed mind"})
	if resp.StatusCode != http.StatusOK || out["plan"].(map[string]any)["status"] != "cancelled" || out["plan"].(map[string]any)["dismissedAt"] == nil {
		t.Fatalf("cancel plan = %d %v", resp.StatusCode, out)
	}
	if resp, _ = doJSON(t, http.MethodGet, ts.URL+"/watch-plans/missing", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing plan status = %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, http.MethodPost, ts.URL+"/watch-plans/missing/start", map[string]any{}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing start status = %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, http.MethodPost, ts.URL+"/watch-plans", map[string]any{"symbol": "ETHUSDT"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid plan status = %d", resp.StatusCode)
	}

	// Agent review status/settings/run.
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/agent/review", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("review status = %d %v", resp.StatusCode, out)
	}
	if settings := out["settings"].(map[string]any); settings["intervalSeconds"].(float64) != 900 {
		t.Fatalf("default review settings = %v", settings)
	}
	resp, out = doJSON(t, http.MethodPut, ts.URL+"/agent/review/settings", map[string]any{
		"enabled": true, "intervalSeconds": 300.0, "maxPerDay": 5.0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put review settings = %d %v", resp.StatusCode, out)
	}
	if s := out["settings"].(map[string]any); s["intervalSeconds"].(float64) != 300 || s["maxPerDay"].(float64) != 5 {
		t.Fatalf("updated review settings = %v", s)
	}
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/agent/review/run?wait=1", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("run review = %d %v", resp.StatusCode, out)
	}
	if rec := out["record"].(map[string]any); rec["status"] != "done" || rec["trigger"] != "manual" || rec["model"] != "Test Model" {
		t.Fatalf("review record = %v", rec)
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/agent/review", nil)
	if resp.StatusCode != http.StatusOK || out["lastStatus"] != "done" || out["lastModel"] != "Test Model" || len(out["history"].([]any)) != 1 {
		t.Fatalf("review status after run = %d %v", resp.StatusCode, out)
	}
	if hist0 := out["history"].([]any)[0].(map[string]any); hist0["sessionId"] != "s1" || hist0["runId"] != "cr-test" {
		t.Fatalf("review history metadata = %v", hist0)
	}
	// Structured watcher/scheduler log captures transitions, explicit starts,
	// dismissals and review lifecycle without ticking noise.
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch/log?limit=50", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("watch log = %d %v", resp.StatusCode, out)
	}
	logEntries := out["entries"].([]any)
	events := map[string]bool{}
	for _, raw := range logEntries {
		e := raw.(map[string]any)
		events[e["event"].(string)] = true
	}
	for _, want := range []string{"watch.created", "watch.ready", "watch.started", "watch.dismissed", "review.started", "review.done"} {
		if !events[want] {
			t.Fatalf("watch log missing %q: %v", want, events)
		}
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/watch/log?planId="+id+"&limit=50", nil)
	if resp.StatusCode != http.StatusOK || len(out["entries"].([]any)) == 0 {
		t.Fatalf("filtered watch log = %d %v", resp.StatusCode, out)
	}
}
