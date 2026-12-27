package portfolio

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/store"
)

type testEnv struct {
	now       time.Time
	svc       *Service
	baselines []Baseline
	saved     []store.PortfolioEquity
	hist      []store.PortfolioEquity
	audits    []string
	tradeFrom time.Time
}

func newTestEnv(t0 time.Time) *testEnv {
	env := &testEnv{now: t0}
	svc := NewService()
	svc.SetNow(func() time.Time { return env.now })
	svc.SetMode("testnet")
	svc.SetSaveBaseline(func(b Baseline) error {
		env.baselines = append(env.baselines, b)
		return nil
	})
	svc.SetSaveSnapshot(func(e store.PortfolioEquity) error {
		env.saved = append(env.saved, e)
		env.hist = append(env.hist, e)
		return nil
	})
	svc.SetHistory(func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error) {
		out := []store.PortfolioEquity{}
		for _, h := range env.hist {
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
	svc.SetTrading(func(from, to time.Time) (Trading, error) {
		env.tradeFrom = from
		return Trading{Trades: 4, Fees: 1.5, RealizedNet: 12}, nil
	})
	svc.SetAudit(func(actor, action, detail string, ts time.Time) {
		env.audits = append(env.audits, action+":"+detail)
	})
	env.svc = svc
	return env
}

func snapAt(ts time.Time, total float64) Snapshot {
	return Snapshot{Time: ts, Total: total, Quote: total * 0.5, BaseValue: total * 0.5, Priced: true}
}

func TestRecordBaselineSamplingAndStats(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	env := newTestEnv(t0)
	// Unpriced snapshots are ignored and do not create a baseline.
	if err := env.svc.Record(Snapshot{Time: t0, Priced: false}); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.svc.Baseline(); ok || len(env.baselines) != 0 {
		t.Fatal("unpriced snapshot must not create baseline")
	}
	if err := env.svc.Record(snapAt(t0, 1000)); err != nil {
		t.Fatal(err)
	}
	b, ok := env.svc.Baseline()
	if !ok || b.Equity != 1000 || b.Source != SourceAuto || !b.StartedAt.Equal(t0) || b.Mode != "testnet" {
		t.Fatalf("auto baseline = %+v ok=%v", b, ok)
	}
	if len(env.baselines) != 1 || len(env.saved) != 1 {
		t.Fatalf("saved baseline/history = %d/%d", len(env.baselines), len(env.saved))
	}
	// Within interval with small change: not written.
	env.now = t0.Add(30 * time.Second)
	if err := env.svc.Record(snapAt(env.now, 1002)); err != nil {
		t.Fatal(err)
	}
	if len(env.saved) != 1 {
		t.Fatalf("unexpected dense snapshot: %d", len(env.saved))
	}
	// After interval: written.
	env.now = t0.Add(90 * time.Second)
	if err := env.svc.Record(snapAt(env.now, 1050)); err != nil {
		t.Fatal(err)
	}
	if len(env.saved) != 2 {
		t.Fatalf("interval snapshot not saved: %d", len(env.saved))
	}
	// Large move >0.5% after >=10s: written immediately.
	env.now = t0.Add(120 * time.Second)
	if err := env.svc.Record(snapAt(env.now, 900)); err != nil {
		t.Fatal(err)
	}
	if len(env.saved) != 3 {
		t.Fatalf("large-move snapshot not saved: %d", len(env.saved))
	}
	stats, err := env.svc.Stats(snapAt(env.now, 900), "all")
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if !stats.HasBaseline || stats.Baseline == nil || stats.Baseline.Equity != 1000 {
		t.Fatalf("stats baseline = %+v", stats.Baseline)
	}
	if math.Abs(stats.TotalPnL+100) > 1e-9 || math.Abs(stats.TotalReturnPct+10) > 1e-9 {
		t.Fatalf("total pnl = %v/%v", stats.TotalPnL, stats.TotalReturnPct)
	}
	if math.Abs(stats.Peak-1050) > 1e-9 || math.Abs(stats.Drawdown-150) > 1e-9 || math.Abs(stats.MaxDrawdown-150) > 1e-9 {
		t.Fatalf("drawdown stats = peak %v drawdown %v max %v", stats.Peak, stats.Drawdown, stats.MaxDrawdown)
	}
	if math.Abs(stats.DrawdownPct-150.0/1050*100) > 1e-6 {
		t.Fatalf("drawdown pct = %v", stats.DrawdownPct)
	}
	if stats.Trading == nil || stats.Trading.Trades != 4 {
		t.Fatalf("trading stats = %+v", stats.Trading)
	}
	if !env.tradeFrom.Equal(t0) {
		t.Fatalf("trading from = %v, want baseline start %v", env.tradeFrom, t0)
	}
	if len(stats.Points) < 3 {
		t.Fatalf("stats points = %+v", stats.Points)
	}
}

func TestStatsPeriodChangeAndTradingWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	env := newTestEnv(t0)
	svc := env.svc
	// Manual baseline 10 days ago and daily history; current at day 10 is 1700.
	env.now = t0.Add(-10 * 24 * time.Hour)
	if _, err := svc.SetBaseline(1000, env.now, "manual", "user"); err != nil {
		t.Fatalf("SetBaseline: %v", err)
	}
	start := env.now
	for d := 1; d <= 10; d++ {
		env.hist = append(env.hist, store.PortfolioEquity{
			TS: start.Add(time.Duration(d) * 24 * time.Hour), Total: 1000 + float64(d)*70, Priced: true,
		})
	}
	now := start.Add(10 * 24 * time.Hour)
	env.now = now
	stats, err := svc.Stats(snapAt(now, 1700), "7d")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Period != "7d" || !stats.PeriodFrom.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("period = %q from=%v", stats.Period, stats.PeriodFrom)
	}
	// Value at/just before periodFrom is day 3 = 1210.
	if math.Abs(stats.PeriodStartEquity-1210) > 1e-9 {
		t.Fatalf("period start equity = %v, want 1210", stats.PeriodStartEquity)
	}
	if math.Abs(stats.PeriodPnL-490) > 1e-9 {
		t.Fatalf("period pnl = %v, want 490", stats.PeriodPnL)
	}
	if !env.tradeFrom.Equal(now.Add(-7 * 24 * time.Hour)) {
		t.Fatalf("trading window from = %v", env.tradeFrom)
	}
	// 30d period is clamped to baseline start if baseline is newer.
	env.now = now
	stats30, err := svc.Stats(snapAt(now, 1700), "30d")
	if err != nil {
		t.Fatal(err)
	}
	if !stats30.PeriodFrom.Equal(start) || math.Abs(stats30.PeriodPnL-700) > 1e-9 {
		t.Fatalf("30d clamped period = %+v", stats30)
	}
}

func TestBaselineManualRebaseLoadJSONAndNoOverwrite(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env := newTestEnv(t0)
	svc := env.svc
	if _, err := svc.SetBaseline(0, t0, "", "user"); err == nil {
		t.Fatal("zero baseline should fail")
	}
	b, err := svc.SetBaseline(5000, t0.Add(-24*time.Hour), "remembered", "user")
	if err != nil || b.Equity != 5000 || b.Source != SourceManual || b.Actor != "user" {
		t.Fatalf("manual baseline = %+v err=%v", b, err)
	}
	// Recording a snapshot must not overwrite an explicit baseline.
	if err := svc.Record(snapAt(t0, 5200)); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Baseline()
	if got.Equity != 5000 || got.Source != SourceManual {
		t.Fatalf("baseline overwritten: %+v", got)
	}
	rebased, err := svc.Rebase("operator", "new start")
	if err != nil || rebased.Equity != 5200 || rebased.Source != SourceRebase || rebased.Note != "new start" || !rebased.StartedAt.Equal(t0) {
		t.Fatalf("rebased = %+v err=%v", rebased, err)
	}
	raw, _ := json.Marshal(rebased)
	svc2 := NewService()
	if err := svc2.LoadBaselineJSON(string(raw)); err != nil {
		t.Fatalf("LoadBaselineJSON: %v", err)
	}
	loaded, ok := svc2.Baseline()
	if !ok || loaded.Equity != 5200 || loaded.Source != SourceRebase {
		t.Fatalf("loaded baseline = %+v ok=%v", loaded, ok)
	}
	// Rebase without any snapshot fails.
	svc3 := NewService()
	if _, err := svc3.Rebase("user", ""); err == nil || !strings.Contains(err.Error(), "no priced") {
		t.Fatalf("rebase without snapshot err = %v", err)
	}
	// Conversion from manager equity preserves assets.
	eq := manager.GlobalEquity{
		Total: 2100, Quote: 1000, BaseValue: 1100, Priced: true,
		Assets: []manager.EquityAsset{{Asset: "ETH", Symbol: "ETHUSDT", Amount: 0.5, Price: 2200, Value: 1100}},
	}
	s := FromGlobalEquity(eq, t0)
	if s.Total != 2100 || len(s.Assets) != 1 || s.Assets[0].Symbol != "ETHUSDT" {
		t.Fatalf("FromGlobalEquity = %+v", s)
	}
}
