package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/store"
)

func newObsWebServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	mgr := newTestManager()
	bus := events.NewBus(20)
	srv := New(mgr, bus)
	srv.SetSymbols([]string{"ETHUSDT"})
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	srv.SetReconcileStatus(func() observability.ReconcileStatus {
		return observability.ReconcileStatus{
			CheckedAt: now, QuoteExpected: 100, QuoteActual: 101.5, BaseExpected: 1, BaseActual: 1,
			QuoteDrift: 1.5, BaseDrift: 0, OK: false,
		}
	})
	srv.SetAlerts(func(limit int) []observability.Alert {
		return []observability.Alert{{Time: now, Severity: observability.SeverityWarning, Type: "reconcile_drift", Message: "quote drift detected"}}
	})
	srv.SetAudit(func(int) ([]store.AuditRecord, error) {
		return []store.AuditRecord{{ID: 1, Actor: "system", Action: "bot.started", Detail: "bot-1", TS: now}}, nil
	})
	srv.SetTrades(func(string, int) ([]store.TradeRecord, error) {
		return []store.TradeRecord{{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 2000, Qty: 0.01, Fee: 0.02, OrderID: "o-1", TS: now}}, nil
	})
	srv.SetDecisions(func(int) ([]store.DecisionRecord, error) {
		return []store.DecisionRecord{{ID: 1, TS: now, Action: "start_bot", Summary: "Start grid", Rationale: "forecast range", Agent: "test-agent", Session: "s1"}}, nil
	})
	srv.SetAgentActions(func(decisionID int64, limit int) ([]store.AgentAction, error) {
		return []store.AgentAction{{ID: 1, TS: now.Add(time.Second), Agent: "test-agent", Session: "s1", DecisionID: 1, Tool: "start_bot", Args: `{"symbol":"ETHUSDT"}`, Result: "started bot bot-1", DurationMS: 5, Mutating: true}}, nil
	})
	srv.SetEquityTotals(func(int) ([]store.EquityTotal, error) {
		return []store.EquityTotal{{Bucket: "2026-12-17T10:00", TS: now, NetWorth: 1000, Realized: 1, Unrealized: 2}}, nil
	})
	srv.SetLogs(func(int) ([]string, error) { return []string{"INFO hello log"}, nil })
	srv.SetForecast(func(_ context.Context, symbol, _ string) (forecast.Forecast, error) {
		return forecast.Forecast{Symbol: symbol, LastPrice: 2000, Regime: forecast.RegimeRange, GridViable: true, Direction: forecast.DirectionFlat, VolForecastPct: 0.4, AbsVolForecastPct: 0.3, RangeForecastPct: 0.7, SuggestedPriceRange: 80, Reason: "reason-text"}, nil
	})
	srv.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{Symbol: symbol, WindowHours: hours, Score: 0.2, Label: news.LabelBullish, Articles: 3, Relevant: 1, Headlines: []news.Headline{{Source: "Demo", Title: "Headline title", Sentiment: 0.2, SentimentLabel: news.LabelBullish, PublishedAt: now}}}, nil
	})
	srv.SetForward(func() []observability.ForwardRun {
		return []observability.ForwardRun{{Name: "15m", UpdatedAt: "2026-12-17T10:00:00Z", ReceivedAt: now, Stale: false, Summary: []byte(`{"forecast":{"overall":{"n":10}}}`)}}
	})
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Hub().Close(); ts.Close() })
	return ts, srv
}

func TestStatusPartialShowsHaltedDriftAndAlerts(t *testing.T) {
	ts, srv := newObsWebServer(t)
	// Halt through manager exposed via server: start manager pointer? Use a fresh
	// request after calling status on the existing manager via a direct halt
	// isn't exposed; verify drift/alerts/health first.
	resp, err := http.Get(ts.URL + "/ui/status")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{"Daemon OK", "DRIFT WARN", "quote drift detected", "Budget:", "Recent agent decisions", "Start grid", "/obs/agent?decision=1"} {
		if !strings.Contains(text, want) {
			t.Errorf("status partial missing %q:\n%s", want, text)
		}
	}
	_ = srv
	// Halted banner via direct manager status is covered by using a manager here.
	mgr := newTestManager()
	mgr.Halt()
	srv2 := New(mgr, events.NewBus(10))
	mux := http.NewServeMux()
	srv2.Register(mux)
	ts2 := httptest.NewServer(mux)
	defer ts2.Close()
	defer srv2.Hub().Close()
	resp2, _ := http.Get(ts2.URL + "/ui/status")
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(b2), "TRADING HALTED") {
		t.Errorf("halted banner missing: %s", b2)
	}
}

func TestObservabilityPagesRender(t *testing.T) {
	ts, _ := newObsWebServer(t)
	cases := map[string][]string{
		"/obs/audit":     {"Audit log", "bot.started"},
		"/obs/trades":    {"Trades", "ETHUSDT", "BUY"},
		"/obs/decisions": {"Agent decisions", "Start grid", "forecast range"},
		"/obs/history":   {"Equity history", "2026-12-17T10:00"},
		"/obs/forecast":  {"Market forecast", "range", "Headline title", "reason-text", "15m", "FRESH"},
		"/obs/logs":      {"Daemon log", "INFO hello log"},
		"/obs/alerts":    {"Alerts", "reconcile_drift", "quote drift detected"},
	}
	for path, wants := range cases {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status=%d", path, resp.StatusCode)
		}
		text := string(body)
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("%s missing %q", path, w)
			}
		}
		if !strings.Contains(text, `hx-get="/ui/status"`) {
			t.Errorf("%s missing status polling container", path)
		}
	}
}

func TestDashboardHasReconnectAndPolling(t *testing.T) {
	ts, _ := newObsWebServer(t)
	resp, _ := http.Get(ts.URL + "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{`id="ws-status"`, "__gullveig", "connectWS", `hx-get="/ui/status"`, `hx-get="/ui/bots"`, "Forecast", "History", "Audit", "Logs"} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
}

func TestAgentTimelineFilterAndExport(t *testing.T) {
	ts, _ := newObsWebServer(t)
	resp, err := http.Get(ts.URL + "/obs/agent?decision=1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(text, "decision #1") || !strings.Contains(text, "started bot bot-1") {
		t.Fatalf("agent page bad: %d %s", resp.StatusCode, text)
	}
	if strings.Contains(text, "bot.started") {
		// filtered timeline should not include unrelated audit entries
		t.Fatalf("filtered timeline should exclude audit: %s", text)
	}
	resp, _ = http.Get(ts.URL + "/obs/agent?format=json")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `"timeline"`) || !strings.Contains(string(body), `test-agent/s1`) {
		t.Fatalf("json export bad: %s", body)
	}
}

func TestBotsFragmentHasPollingAndErrors(t *testing.T) {
	ts, mgr, _ := newTestServer(t)
	if _, err := mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, Interval: time.Hour, StartPrice: 2000,
	}); err != nil {
		t.Fatal(err)
	}
	resp, _ := http.Get(ts.URL + "/ui/bots")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, want := range []string{`hx-trigger="every 5s"`, "<th>Ticks</th>", "<th>Last error</th>"} {
		if !strings.Contains(text, want) {
			t.Errorf("bots fragment missing %q", want)
		}
	}
}

func TestWebSocketRejectsCrossOrigin(t *testing.T) {
	ts, _, _ := newTestServer(t)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	hdr := http.Header{"Origin": {"https://evil.example"}}
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr); err == nil {
		t.Fatal("cross-origin websocket should be rejected")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got resp=%v err=%v", resp, err)
	}
}
