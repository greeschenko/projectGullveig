package watch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func strPtr(v string) *string { return &v }

func TestCreatePlanDefaultsAndValidation(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	e := NewEngine(nil)
	e.SetNow(func() time.Time { return now })

	p, err := e.CreatePlan(context.Background(), Plan{Symbol: " ethusdt ", Strategy: "grid", BudgetQuote: 300}, "agent")
	if err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	if p.ID == "" || p.Symbol != "ETHUSDT" || p.Status != StatusWatching {
		t.Fatalf("unexpected plan: %+v", p)
	}
	if p.ApprovalMode != ApprovalAgentReview || p.Conditions.ConfirmChecks != 3 {
		t.Fatalf("defaults not applied: %+v", p)
	}
	if !p.ExpiresAt.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("expiresAt = %v, want +24h", p.ExpiresAt)
	}

	for _, bad := range []Plan{
		{Strategy: "grid"},
		{Symbol: "ETHUSDT"},
		{Symbol: "ETHUSDT", Strategy: "grid", BudgetQuote: -1},
		{Symbol: "ETHUSDT", Strategy: "grid", ApprovalMode: "yolo"},
		{Symbol: "ETHUSDT", Strategy: "grid", ExpiresAt: now.Add(-time.Minute)},
	} {
		if _, err := e.CreatePlan(context.Background(), bad, "agent"); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
}

func TestEvaluateConfirmationHysteresisAndOnReady(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var snap Snapshot
	e := NewEngine(func(context.Context, string) (Snapshot, error) { return snap, nil })
	e.SetNow(func() time.Time { return now })
	readyCalls := 0
	var readyPlan Plan
	e.SetOnReady(func(p Plan) { readyCalls++; readyPlan = p })

	p, err := e.CreatePlan(context.Background(), Plan{
		Symbol: "ETHUSDT", Strategy: "grid", BudgetQuote: 300,
		Conditions: Conditions{Regime: []string{"range"}, MinATR: 8, ConfirmChecks: 3},
	}, "agent")
	if err != nil {
		t.Fatal(err)
	}

	snap = Snapshot{Symbol: "ETHUSDT", Price: 2000, ATR: 12, Regime: "high_vol"}
	e.Evaluate(context.Background())
	got, _ := e.Plan(p.ID)
	if got.Status != StatusWatching || got.ConfirmCount != 0 || !got.LastCheckedAt.Equal(now) {
		t.Fatalf("high_vol pass = %+v", got)
	}
	if !strings.Contains(got.Progress, "regime=high_vol") {
		t.Fatalf("progress should explain failure: %q", got.Progress)
	}

	snap = Snapshot{Symbol: "ETHUSDT", Price: 2000, ATR: 12, Regime: "range"}
	e.Evaluate(context.Background())
	e.Evaluate(context.Background())
	got, _ = e.Plan(p.ID)
	if got.ConfirmCount != 2 || got.Status != StatusWatching {
		t.Fatalf("after 2 confirmations: %+v", got)
	}
	if readyCalls != 0 {
		t.Fatalf("ready called early: %d", readyCalls)
	}

	// One failing check resets the confirmation streak.
	snap.ATR = 5
	e.Evaluate(context.Background())
	got, _ = e.Plan(p.ID)
	if got.ConfirmCount != 0 || got.Status != StatusWatching {
		t.Fatalf("ATR failure should reset confirm count: %+v", got)
	}

	snap.ATR = 12
	for i := 0; i < 3; i++ {
		e.Evaluate(context.Background())
	}
	got, _ = e.Plan(p.ID)
	if got.Status != StatusReady || got.ReadyAt.IsZero() {
		t.Fatalf("expected ready: %+v", got)
	}
	if readyCalls != 1 || readyPlan.ID != p.ID {
		t.Fatalf("onReady calls = %d, plan=%+v", readyCalls, readyPlan)
	}
	// Further evaluation must not re-fire readiness.
	e.Evaluate(context.Background())
	if readyCalls != 1 {
		t.Fatalf("onReady re-fired: %d", readyCalls)
	}
	if res := e.Results(10); len(res) == 0 || res[0].Status != StatusReady {
		t.Fatalf("results = %+v", res)
	}
}

func TestEvaluateExpiryAndCancel(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	e := NewEngine(func(context.Context, string) (Snapshot, error) {
		return Snapshot{Symbol: "ETHUSDT", Price: 2000, ATR: 15, Regime: "range"}, nil
	})
	e.SetNow(func() time.Time { return now })
	p, err := e.CreatePlan(context.Background(), Plan{
		Symbol: "ETHUSDT", Strategy: "grid",
		Conditions: Conditions{Regime: []string{"range"}, ConfirmChecks: 10},
		ExpiresAt:  now.Add(time.Hour),
	}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	e.Evaluate(context.Background())
	now = now.Add(2 * time.Hour)
	e.Evaluate(context.Background())
	got, _ := e.Plan(p.ID)
	if got.Status != StatusExpired || got.Progress != "expired" {
		t.Fatalf("expected expired: %+v", got)
	}

	p2, err := e.CreatePlan(context.Background(), Plan{Symbol: "BTCUSDT", Strategy: "grid"}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := e.CancelPlan(context.Background(), p2.ID, "user", "changed mind")
	if err != nil {
		t.Fatalf("CancelPlan: %v", err)
	}
	if cancelled.Status != StatusCancelled || cancelled.Reason != "changed mind" {
		t.Fatalf("cancelled = %+v", cancelled)
	}
	if _, err := e.StartPlan(context.Background(), p2.ID, "user", 2000); err == nil {
		t.Fatal("cancelled plan must not start")
	}
}

func TestApprovalModesAndLiveMode(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	started := 0
	e := NewEngine(func(context.Context, string) (Snapshot, error) {
		return Snapshot{Symbol: "ETHUSDT", Price: 2000, ATR: 15, Regime: "range"}, nil
	})
	e.SetNow(func() time.Time { return now })
	e.SetStartFunc(func(_ context.Context, p Plan, price float64) (string, string, error) {
		started++
		if price != 2000 {
			t.Fatalf("start price = %v", price)
		}
		return "bot-1", "run-1", nil
	})
	e.SetLiveMode(true)
	if _, err := e.CreatePlan(context.Background(), Plan{Symbol: "ETHUSDT", Strategy: "grid", ApprovalMode: ApprovalAuto}, "agent"); err == nil {
		t.Fatal("auto plan should be rejected in live mode")
	}

	e.SetLiveMode(false)
	p, err := e.CreatePlan(context.Background(), Plan{Symbol: "ETHUSDT", Strategy: "grid", ApprovalMode: ApprovalAuto, Conditions: Conditions{Regime: []string{"*"}, ConfirmChecks: 1}}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	e.Evaluate(context.Background())
	got, _ := e.Plan(p.ID)
	if got.Status != StatusStarted || got.BotID != "bot-1" || started != 1 {
		t.Fatalf("auto start failed: %+v started=%d", got, started)
	}
	if _, err := e.UpdatePlan(context.Background(), p.ID, PatchPlan{Reason: strPtr("nope")}, "user"); err == nil {
		t.Fatal("started plan must not be editable")
	}

	// Start failure blocks the plan and records an error.
	fail, err := e.CreatePlan(context.Background(), Plan{Symbol: "ETHUSDT", Strategy: "grid", Conditions: Conditions{Regime: []string{"range"}, ConfirmChecks: 1}}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	e.SetStartFunc(func(context.Context, Plan, float64) (string, string, error) {
		return "", "", errors.New("max bots reached")
	})
	if _, err := e.StartPlan(context.Background(), fail.ID, "user", 2000); err == nil || !strings.Contains(err.Error(), "max bots") {
		t.Fatalf("start error = %v", err)
	}
	got, _ = e.Plan(fail.ID)
	if got.Status != StatusBlocked || !strings.Contains(got.Error, "max bots") {
		t.Fatalf("blocked plan = %+v", got)
	}

	// Updating a blocked plan resets it to watching with a fresh confirm streak.
	upd, err := e.UpdatePlan(context.Background(), fail.ID, PatchPlan{Reason: strPtr("retry later")}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	if upd.Status != StatusWatching || upd.ConfirmCount != 0 || upd.Reason != "retry later" {
		t.Fatalf("updated = %+v", upd)
	}
}

func TestUpdatePlanValidationAndPersistence(t *testing.T) {
	e := NewEngine(nil)
	var saved []Plan
	e.SetSaver(func(list []Plan) error {
		saved = append([]Plan(nil), list...)
		return nil
	})
	p, err := e.CreatePlan(context.Background(), Plan{Symbol: "ETHUSDT", Strategy: "grid"}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	mode := "notify"
	bq := 500.0
	cond := Conditions{Regime: []string{"TREND"}, MaxAbsTrendPct: 1.5, ConfirmChecks: 2}
	upd, err := e.UpdatePlan(context.Background(), p.ID, PatchPlan{ApprovalMode: &mode, BudgetQuote: &bq, Conditions: &cond}, "user")
	if err != nil {
		t.Fatalf("UpdatePlan: %v", err)
	}
	if upd.ApprovalMode != ApprovalNotify || upd.BudgetQuote != 500 || upd.Conditions.Regime[0] != "trend" || upd.Conditions.ConfirmChecks != 2 {
		t.Fatalf("updated = %+v", upd)
	}
	if len(saved) == 0 || saved[len(saved)-1].BudgetQuote != 500 {
		t.Fatalf("plan changes not persisted: %+v", saved)
	}
	bad := -5.0
	if _, err := e.UpdatePlan(context.Background(), p.ID, PatchPlan{BudgetQuote: &bad}, "user"); err == nil {
		t.Fatal("negative budget should fail")
	}

	// Reloading from persistence preserves plans and defaults.
	e2 := NewEngine(nil)
	e2.SetPlans(saved)
	if got, ok := e2.Plan(p.ID); !ok || got.BudgetQuote != 500 {
		t.Fatalf("reloaded plan = %+v ok=%v", got, ok)
	}
	if len(e2.Summary()) != 1 {
		t.Fatalf("summary = %v", e2.Summary())
	}
}

func TestEvaluateConditionsRegimeAndMetrics(t *testing.T) {
	ok, progress := EvaluateConditions(Conditions{Regime: []string{"trend"}, MaxAbsTrendPct: 2, MinRangePct: 1}, Snapshot{Regime: "trend_up", TrendPct: -1.5, RangePct: 1.2})
	if !ok || !strings.Contains(progress, "conditions met") {
		t.Fatalf("trend wildcard should match: ok=%v progress=%q", ok, progress)
	}
	ok, progress = EvaluateConditions(Conditions{MinATR: 10, MaxVolPercentile: 0.5}, Snapshot{ATR: 5, VolPercentile: 0.8})
	if ok || !strings.Contains(progress, "ATR") || !strings.Contains(progress, "volPctl") {
		t.Fatalf("expected both failures: ok=%v %q", ok, progress)
	}
}
