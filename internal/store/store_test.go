package store

import (
	"path/filepath"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSaveAndListBots(t *testing.T) {
	s := newStore(t)
	b := BotRecord{
		ID: "bot-1", Symbol: "ETHUSDT", Strategy: "grid",
		ParamsJSON: `{"gridSize":4}`, Status: "running", Mode: "testnet",
		BudgetQuote: 500, BudgetBase: 0.1, CreatedAt: time.Unix(1000, 0).UTC(),
	}
	if err := s.SaveBot(b); err != nil {
		t.Fatalf("SaveBot failed: %v", err)
	}
	bots, err := s.ListBots()
	if err != nil {
		t.Fatalf("ListBots failed: %v", err)
	}
	if len(bots) != 1 {
		t.Fatalf("expected 1 bot, got %d", len(bots))
	}
	if bots[0].ID != "bot-1" || bots[0].Symbol != "ETHUSDT" || bots[0].BudgetQuote != 500 {
		t.Fatalf("unexpected bot: %+v", bots[0])
	}
}

func TestSaveBotUpsert(t *testing.T) {
	s := newStore(t)
	b := BotRecord{ID: "bot-1", Symbol: "ETHUSDT", Strategy: "grid", Status: "running", Mode: "testnet"}
	_ = s.SaveBot(b)
	b.Status = "stopped"
	if err := s.SaveBot(b); err != nil {
		t.Fatal(err)
	}
	bots, _ := s.ListBots()
	if len(bots) != 1 || bots[0].Status != "stopped" {
		t.Fatalf("upsert failed: %+v", bots)
	}
}

func TestDeleteBot(t *testing.T) {
	s := newStore(t)
	_ = s.SaveBot(BotRecord{ID: "bot-1"})
	if err := s.DeleteBot("bot-1"); err != nil {
		t.Fatal(err)
	}
	bots, _ := s.ListBots()
	if len(bots) != 0 {
		t.Fatalf("expected 0 bots after delete, got %d", len(bots))
	}
}

func TestSaveAndListTrades(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 3; i++ {
		err := s.SaveTrade(TradeRecord{
			BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY",
			Price: 2000, Qty: 0.01, Fee: 0.01, OrderID: "o",
			TS: time.Unix(int64(1000+i), 0).UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	trades, err := s.ListTrades("bot-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 2 {
		t.Fatalf("expected 2 trades (limit), got %d", len(trades))
	}
	// most recent first
	if trades[0].TS.Before(trades[1].TS) {
		t.Error("trades should be most-recent-first")
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SaveBot(BotRecord{ID: "bot-x", Symbol: "BTCUSDT", Strategy: "grid"})
	_ = s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	bots, _ := s2.ListBots()
	if len(bots) != 1 || bots[0].ID != "bot-x" {
		t.Fatalf("data not persisted across reopen: %+v", bots)
	}
}

func TestAudit(t *testing.T) {
	s := newStore(t)
	if err := s.RecordAudit("system", "bot.started", "bot-1", time.Unix(1000, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAudit("agent", "risk.halt", "", time.Unix(1001, 0).UTC()); err != nil {
		t.Fatal(err)
	}

	entries, err := s.ListAudit(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 audit entries, got %d", len(entries))
	}
	// most recent first
	if entries[0].Action != "risk.halt" || entries[0].Actor != "agent" {
		t.Fatalf("unexpected newest: %+v", entries[0])
	}
	if entries[1].Action != "bot.started" || entries[1].Detail != "bot-1" {
		t.Fatalf("unexpected oldest: %+v", entries[1])
	}

	limited, _ := s.ListAudit(1)
	if len(limited) != 1 {
		t.Fatalf("limit=1 should return 1 entry, got %d", len(limited))
	}
}

func TestEquity(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 3; i++ {
		if err := s.SaveEquity(EquityRecord{
			BotID: "bot-1", TS: time.Unix(int64(1000+i), 0).UTC(),
			NetWorth: float64(100 + i), Realized: float64(i), Unrealized: 1, Drawdown: 0.5,
		}); err != nil {
			t.Fatal(err)
		}
	}
	eq, err := s.ListEquity("bot-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(eq) != 2 {
		t.Fatalf("expected 2 equity rows, got %d", len(eq))
	}
	// chronological: last two are netWorth 101 then 102
	if eq[0].NetWorth != 101 || eq[1].NetWorth != 102 {
		t.Fatalf("unexpected order/values: %+v", eq)
	}
}

func TestSettings(t *testing.T) {
	s := newStore(t)
	if _, ok, _ := s.GetSetting("risk"); ok {
		t.Fatal("setting should be empty initially")
	}
	_ = s.SetSetting("risk", "a")
	_ = s.SetSetting("risk", "b")
	v, ok, err := s.GetSetting("risk")
	if err != nil || !ok || v != "b" {
		t.Fatalf("GetSetting = %q,%v,%v", v, ok, err)
	}
}

func TestDecisionsAndEquityTotals(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	if err := s.SaveDecision("start grid", "low vol", "start_bot", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDecision("stop grid", "trend", "stop_bot", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ds, err := s.ListDecisions(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].Action != "stop_bot" || ds[1].Summary != "start grid" {
		t.Fatalf("decisions = %+v", ds)
	}
	// Two bots saved in the same minute should aggregate into one bucket.
	_ = s.SaveEquity(EquityRecord{BotID: "bot-1", TS: t0, NetWorth: 100, Realized: 1, Unrealized: 2})
	_ = s.SaveEquity(EquityRecord{BotID: "bot-2", TS: t0.Add(2 * time.Second), NetWorth: 50, Realized: 0, Unrealized: 1})
	_ = s.SaveEquity(EquityRecord{BotID: "bot-1", TS: t0.Add(time.Minute), NetWorth: 120, Realized: 2, Unrealized: 3})
	ts, err := s.ListEquityTotals(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].NetWorth != 150 || ts[1].NetWorth != 120 {
		t.Fatalf("totals = %+v", ts)
	}
}

func TestAgentActionsAndDecisionIDs(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	id, err := s.SaveDecisionFull("start grid", "range regime", "start_bot", "agent-1", "sess-1", t0)
	if err != nil || id == 0 {
		t.Fatalf("SaveDecisionFull id=%d err=%v", id, err)
	}
	d, err := s.GetDecision(id)
	if err != nil || d.Agent != "agent-1" || d.Session != "sess-1" || d.Action != "start_bot" {
		t.Fatalf("GetDecision = %+v err=%v", d, err)
	}
	aid, err := s.SaveAgentAction(AgentAction{
		TS: t0, Agent: "agent-1", Session: "sess-1", DecisionID: id, Tool: "start_bot",
		Args: `{"symbol":"ETHUSDT"}`, Result: "started", DurationMS: 12, Mutating: true,
	})
	if err != nil || aid == 0 {
		t.Fatalf("SaveAgentAction id=%d err=%v", aid, err)
	}
	_, _ = s.SaveAgentAction(AgentAction{TS: t0.Add(time.Second), Agent: "agent-1", Tool: "get_status", Result: "ok"})
	all, err := s.ListAgentActions(0, 10)
	if err != nil || len(all) != 2 || all[0].Tool != "get_status" || !all[1].Mutating {
		t.Fatalf("ListAgentActions = %+v err=%v", all, err)
	}
	linked, err := s.ListAgentActions(id, 10)
	if err != nil || len(linked) != 1 || linked[0].DecisionID != id || linked[0].Agent != "agent-1" {
		t.Fatalf("linked actions = %+v err=%v", linked, err)
	}
}

func TestGetBotAndFirstLastEquity(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	_ = s.SaveBot(BotRecord{ID: "bot-1", Symbol: "ETHUSDT", Strategy: "grid", Status: "stopped", CreatedAt: t0})
	rec, ok, err := s.GetBot("bot-1")
	if err != nil || !ok || rec.Status != "stopped" {
		t.Fatalf("GetBot = %+v ok=%v err=%v", rec, ok, err)
	}
	if _, ok, err := s.GetBot("missing"); err != nil || ok {
		t.Fatalf("missing GetBot ok=%v err=%v", ok, err)
	}
	_ = s.SaveEquity(EquityRecord{BotID: "bot-1", TS: t0, NetWorth: 100})
	_ = s.SaveEquity(EquityRecord{BotID: "bot-1", TS: t0.Add(time.Minute), NetWorth: 110})
	first, last, err := s.FirstLastEquity("bot-1")
	if err != nil || first == nil || last == nil || first.NetWorth != 100 || last.NetWorth != 110 {
		t.Fatalf("FirstLastEquity = %+v %+v err=%v", first, last, err)
	}
}

func TestEquityTotalsUsesLatestSnapshotPerRunPerBucket(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	// Same run/bucket written twice (5s sync): only the latest must count.
	_ = s.SaveEquity(EquityRecord{RunID: "run-1", BotID: "bot-1", TS: t0, NetWorth: 100, Fees: 1})
	_ = s.SaveEquity(EquityRecord{RunID: "run-1", BotID: "bot-1", TS: t0.Add(5 * time.Second), NetWorth: 130, Fees: 1})
	_ = s.SaveEquity(EquityRecord{RunID: "run-2", BotID: "bot-2", TS: t0.Add(10 * time.Second), NetWorth: 50, Fees: 0.5})
	tot, err := s.ListEquityTotals(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tot) != 1 || !approx(tot[0].NetWorth, 180) || !approx(tot[0].Fees, 1.5) {
		t.Fatalf("totals = %+v (want net 180, not 280 from summing duplicate snapshots)", tot)
	}
	// Filtered range + downsampling.
	for i := 1; i <= 5; i++ {
		_ = s.SaveEquity(EquityRecord{RunID: "run-1", BotID: "bot-1", TS: t0.Add(time.Duration(i) * time.Minute), NetWorth: 100 + float64(i)})
	}
	all, err := s.ListEquityTotalsFilter(t0.Add(time.Minute), t0.Add(5*time.Minute), 100, 0)
	if err != nil || len(all) != 5 {
		t.Fatalf("range totals len=%d err=%v", len(all), err)
	}
	ds, err := s.ListEquityTotalsFilter(t0.Add(time.Minute), t0.Add(5*time.Minute), 100, 3)
	if err != nil || len(ds) != 3 || !approx(ds[0].NetWorth, 101) || !approx(ds[2].NetWorth, 105) {
		t.Fatalf("downsampled = %+v err=%v", ds, err)
	}
}

func TestTradesFilterAndRunIsolation(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	rows := []TradeRecord{
		{RunID: "run-1", BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 2000, Qty: 0.1, Fee: 0.2, TS: t0},
		{RunID: "run-1", BotID: "bot-1", Symbol: "ETHUSDT", Side: "SELL", Price: 2010, Qty: 0.1, Fee: 0.2, TS: t0.Add(time.Minute)},
		{RunID: "run-2", BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 3000, Qty: 0.05, Fee: 0.15, TS: t0.Add(2 * time.Minute)},
		{RunID: "run-2", BotID: "bot-2", Symbol: "BTCUSDT", Side: "SELL", Price: 40000, Qty: 0.001, Fee: 0.04, TS: t0.Add(3 * time.Minute)},
	}
	for _, r := range rows {
		if err := s.SaveTrade(r); err != nil {
			t.Fatal(err)
		}
	}
	r1, err := s.ListTradesFilter(TradeFilter{RunID: "run-1"})
	if err != nil || len(r1) != 2 {
		t.Fatalf("run-1 trades = %+v err=%v", r1, err)
	}
	sells, err := s.ListTradesFilter(TradeFilter{Symbol: "ETHUSDT", Side: "sell"})
	if err != nil || len(sells) != 1 || sells[0].RunID != "run-1" {
		t.Fatalf("filtered sells = %+v err=%v", sells, err)
	}
	page, err := s.ListTradesFilter(TradeFilter{Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].RunID != "run-2" || page[0].Side != "BUY" {
		t.Fatalf("paged = %+v err=%v", page, err)
	}
	from, to := t0.Add(2*time.Minute), t0.Add(3*time.Minute)
	rng, err := s.ListTradesFilter(TradeFilter{From: from, To: to})
	if err != nil || len(rng) != 2 {
		t.Fatalf("range trades = %+v err=%v", rng, err)
	}
}

func approx(a, b float64) bool {
	if a-b > 1e-9 || b-a > 1e-9 {
		return false
	}
	return true
}

func TestPortfolioEquityStoreHistoryAndPrune(t *testing.T) {
	s := newStore(t)
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if err := s.SavePortfolioEquity(PortfolioEquity{
			TS: t0.Add(time.Duration(i) * time.Minute), Total: 1000 + float64(i)*10,
			Quote: 600, BaseValue: 400 + float64(i)*10, Priced: true, AssetsJSON: `[{"asset":"ETH"}]`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.ListPortfolioEquity(time.Time{}, time.Time{}, 0, 0)
	if err != nil || len(all) != 5 || all[0].Total != 1000 || all[4].Total != 1040 {
		t.Fatalf("all = %+v err=%v", all, err)
	}
	if !all[0].Priced || all[0].AssetsJSON == "" || !all[0].TS.Equal(t0) {
		t.Fatalf("row fields = %+v", all[0])
	}
	rng, err := s.ListPortfolioEquity(t0.Add(time.Minute), t0.Add(3*time.Minute), 0, 0)
	if err != nil || len(rng) != 3 || rng[0].Total != 1010 || rng[2].Total != 1030 {
		t.Fatalf("range = %+v err=%v", rng, err)
	}
	latest, err := s.LatestPortfolioEquity()
	if err != nil || latest == nil || latest.Total != 1040 {
		t.Fatalf("latest = %+v err=%v", latest, err)
	}
	limited, err := s.ListPortfolioEquity(time.Time{}, time.Time{}, 2, 0)
	if err != nil || len(limited) != 2 || limited[0].Total != 1030 || limited[1].Total != 1040 {
		t.Fatalf("limited = %+v err=%v", limited, err)
	}
	ds, err := s.ListPortfolioEquity(time.Time{}, time.Time{}, 0, 3)
	if err != nil || len(ds) != 3 || ds[0].Total != 1000 || ds[2].Total != 1040 {
		t.Fatalf("downsampled = %+v err=%v", ds, err)
	}
	n, err := s.PrunePortfolioEquity(t0.Add(2 * time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("prune n=%d err=%v", n, err)
	}
	remaining, _ := s.ListPortfolioEquity(time.Time{}, time.Time{}, 0, 0)
	if len(remaining) != 3 || remaining[0].Total != 1020 {
		t.Fatalf("remaining = %+v", remaining)
	}
}
