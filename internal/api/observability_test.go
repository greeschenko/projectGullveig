package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/store"
)

func newObsServer(t *testing.T) (*httptest.Server, *observability.Tracker, *observability.ForwardRegistry, *manager.Manager) {
	t.Helper()
	mgr := testMgr()
	tracker := observability.NewTracker()
	reg := observability.NewForwardRegistry()
	srv := New(mgr, nil)
	srv.SetTracker(tracker)
	srv.SetForwardRegistry(reg)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	auditRows := []store.AuditRecord{{ID: 1, Actor: "system", Action: "bot.started", Detail: "bot-1", TS: now}}
	tradeRows := []store.TradeRecord{{ID: 1, BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 100, Qty: 0.1, Fee: 0.01, OrderID: "o-1", TS: now}}
	equityRows := []store.EquityTotal{{Bucket: "2026-12-17T10:00", TS: now, NetWorth: 1000, Realized: 1, Unrealized: 2}}
	decisionRows := []store.DecisionRecord{{ID: 1, TS: now, Summary: "start", Rationale: "because", Action: "start_bot"}}
	srv.SetAudit(func(limit int) (any, error) { return auditRows, nil })
	srv.SetTrades(func(bot string, limit int) (any, error) { return tradeRows, nil })
	srv.SetEquityTotals(func(limit int) (any, error) { return equityRows, nil })
	srv.SetDecisions(func(limit int) (any, error) { return decisionRows, nil })
	var saved []string
	srv.SetDecisionSaver(func(summary, rationale, action string) error {
		saved = append(saved, action)
		return nil
	})
	savedDecisions = &saved
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, tracker, reg, mgr
}

var savedDecisions *[]string

func TestStatusAndMetrics(t *testing.T) {
	ts, tracker, reg, _ := newObsServer(t)
	tracker.RecordReconcile(observability.ReconcileStatus{
		CheckedAt: time.Now().UTC(), QuoteExpected: 100, QuoteActual: 101.5, BaseExpected: 1, BaseActual: 1,
	})
	tracker.Raise(observability.Alert{Type: "reconcile_drift", Severity: observability.SeverityWarning, Message: "drift"})
	_, _ = reg.Put("15m", []byte(`{"updatedAt":"2026-12-17T10:00:00Z"}`))

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status code = %d", resp.StatusCode)
	}
	risk, _ := out["risk"].(map[string]any)
	if risk == nil || risk["halted"] == nil {
		t.Fatalf("missing risk in status: %v", out)
	}
	rec, _ := out["reconcile"].(map[string]any)
	if rec == nil || rec["ok"] != false {
		t.Fatalf("missing reconcile in status: %v", out)
	}
	alerts, _ := out["alerts"].([]any)
	if len(alerts) != 1 {
		t.Fatalf("alerts = %v", out["alerts"])
	}

	mresp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer mresp.Body.Close()
	var mb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := mresp.Body.Read(buf)
		mb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	body := mb.String()
	for _, want := range []string{
		"gullveig_up 1", "gullveig_halted 0", "gullveig_reconcile_ok 0",
		"gullveig_reconcile_quote_drift 1.500000", "gullveig_alerts_recent 1",
		`gullveig_forward_run_stale{name="15m"}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestObservabilityHistoryEndpoints(t *testing.T) {
	ts, _, _, _ := newObsServer(t)
	// decision save via agent/decision
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/agent/decision", map[string]any{
		"summary": "Start grid", "rationale": "ok", "action": "start_bot",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decision save code=%d body=%v", resp.StatusCode, out)
	}
	if savedDecisions == nil || len(*savedDecisions) != 1 || (*savedDecisions)[0] != "start_bot" {
		t.Fatalf("decision saver not called: %v", savedDecisions)
	}
	checks := []struct {
		path string
		key  string
	}{
		{"/audit", "audit"}, {"/trades", "trades"}, {"/equity/totals", "equity"}, {"/decisions", "decisions"},
	}
	for _, c := range checks {
		resp, out := doJSON(t, http.MethodGet, ts.URL+c.path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s code=%d body=%v", c.path, resp.StatusCode, out)
			continue
		}
		arr, _ := out[c.key].([]any)
		if len(arr) != 1 {
			t.Errorf("%s returned %v", c.path, out[c.key])
		}
	}

	// forward push/get/list
	payload := map[string]any{"updatedAt": "2026-12-17T10:00:00Z", "forecast": map[string]any{"overall": map[string]any{"n": 5}}}
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/forward/15m", payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forward put code=%d body=%v", resp.StatusCode, out)
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/forward/15m", nil)
	if resp.StatusCode != http.StatusOK || out["name"] != "15m" {
		t.Fatalf("forward get %d %v", resp.StatusCode, out)
	}
	resp, out = doJSON(t, http.MethodGet, ts.URL+"/forward", nil)
	if runs, _ := out["runs"].([]any); resp.StatusCode != http.StatusOK || len(runs) != 1 {
		t.Fatalf("forward list %d %v", resp.StatusCode, out)
	}
	bad, err := http.Post(ts.URL+"/forward/bad", "application/json", bytes.NewReader([]byte("nope")))
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid forward payload code=%d", bad.StatusCode)
	}
	// verify reconcile handler records tracker
	_ = context.Background()
	resp, _ = doJSON(t, http.MethodGet, ts.URL+"/reconcile", nil)
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("reconcile unconfigured code=%d, want 501", resp.StatusCode)
	}
}
