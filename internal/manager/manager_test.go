package manager

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

type noopBroker struct{}

func (noopBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "noop", nil
}
func (noopBroker) Cancel(context.Context, string) error { return nil }
func (noopBroker) Filters() exchange.SymbolFilters      { return exchange.SymbolFilters{} }

type testStrategy struct {
	inited  bool
	fills   int
	cancels int
}

func (t *testStrategy) Name() string { return "test" }
func (t *testStrategy) Init(context.Context, strategy.Market, map[string]any, *wallet.Ledger) error {
	t.inited = true
	return nil
}
func (t *testStrategy) OnTick(context.Context, strategy.Market) error { return nil }
func (t *testStrategy) OnFill(context.Context, strategy.Fill) error   { t.fills++; return nil }
func (t *testStrategy) OnCancel(context.Context, string)              { t.cancels++ }
func (t *testStrategy) State() any                                    { return nil }

// fakeFillBroker is a Broker that also implements strategy.FillSource.
type fakeFillBroker struct {
	noopBroker
	events []strategy.OrderEvent
}

func (f *fakeFillBroker) PollEvents(context.Context) ([]strategy.OrderEvent, error) {
	ev := f.events
	f.events = nil
	return ev, nil
}

func fixedMarket(context.Context) (strategy.Market, error) {
	return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
}

func newMgr(totalQuote, totalBase float64) *Manager {
	return New(
		totalQuote,
		totalBase,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(_ string, _ strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
}

func req(symbol string, q, b float64) StartRequest {
	return StartRequest{
		Symbol:      symbol,
		Strategy:    "test",
		Params:      map[string]any{},
		BudgetQuote: q,
		BudgetBase:  b,
		Interval:    time.Hour,
		StartPrice:  2000,
	}
}

func TestStartReservesBudget(t *testing.T) {
	m := newMgr(1000, 10)
	_, err := m.Start(context.Background(), req("ETHUSDT", 400, 1))
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if m.ReservedQuote() != 400 || m.ReservedBase() != 1 {
		t.Errorf("reserved quote=%v base=%v, want 400/1", m.ReservedQuote(), m.ReservedBase())
	}
	if len(m.List()) != 1 {
		t.Errorf("expected 1 bot, got %d", len(m.List()))
	}
}

func TestStartBudgetExceeded(t *testing.T) {
	m := newMgr(1000, 10)
	if _, err := m.Start(context.Background(), req("ETHUSDT", 400, 0)); err != nil {
		t.Fatal(err)
	}
	// only 600 quote left
	if _, err := m.Start(context.Background(), req("BTCUSDT", 700, 0)); err == nil {
		t.Fatal("expected insufficient quote budget error")
	}
	// base budget exceeded
	if _, err := m.Start(context.Background(), req("BTCUSDT", 0, 11)); err == nil {
		t.Fatal("expected insufficient base budget error")
	}
}

func TestStopReleasesBudget(t *testing.T) {
	m := newMgr(1000, 10)
	id, err := m.Start(context.Background(), req("ETHUSDT", 400, 2))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(context.Background(), id); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if m.ReservedQuote() != 0 || m.ReservedBase() != 0 {
		t.Errorf("reservation not released: q=%v b=%v", m.ReservedQuote(), m.ReservedBase())
	}
	if len(m.List()) != 0 {
		t.Error("bot should be removed after stop")
	}
}

func TestStopUnknown(t *testing.T) {
	m := newMgr(1000, 10)
	if err := m.Stop(context.Background(), "nope"); err == nil {
		t.Fatal("expected error stopping unknown bot")
	}
}

func TestStopAll(t *testing.T) {
	m := newMgr(1000, 10)
	_, _ = m.Start(context.Background(), req("ETHUSDT", 100, 0))
	_, _ = m.Start(context.Background(), req("BTCUSDT", 100, 0))
	if len(m.List()) != 2 {
		t.Fatalf("expected 2 bots")
	}
	if err := m.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll failed: %v", err)
	}
	if len(m.List()) != 0 || m.ReservedQuote() != 0 {
		t.Error("all bots should be stopped and budget released")
	}
}

func TestStartUnknownStrategy(t *testing.T) {
	m := New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return nil, errUnknownStrategy("x") },
	)
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err == nil {
		t.Fatal("expected unknown strategy error")
	}
	if m.ReservedQuote() != 0 {
		t.Error("budget must not be reserved on failed start")
	}
}

type errUnknownStrategy string

func (e errUnknownStrategy) Error() string { return "unknown strategy: " + string(e) }

func TestSyncRoutesFillsAndCancels(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatal(err)
	}

	broker.events = []strategy.OrderEvent{
		{OrderID: "o1", Status: exchange.OrderStatusFilled, Side: exchange.OrderSideBuy, Price: 2000, Qty: 0.01},
		{OrderID: "o2", Status: exchange.OrderStatusCanceled},
		{OrderID: "o3", Status: exchange.OrderStatusExpired},
	}

	m.syncOnce(context.Background())

	if strat.fills != 1 {
		t.Errorf("fills routed = %d, want 1", strat.fills)
	}
	if strat.cancels != 2 {
		t.Errorf("cancels routed = %d, want 2", strat.cancels)
	}
}

type fakePersist struct {
	savedBots   int
	deletedBots int
	savedTrades int
	audits      int
	equities    int
	lastAction  string
	lastDetail  string
}

func (f *fakePersist) SaveBot(id, symbol, strategyName, paramsJSON, status, mode string, budgetQuote, budgetBase float64, createdAt time.Time) error {
	f.savedBots++
	return nil
}
func (f *fakePersist) DeleteBot(id string) error { f.deletedBots++; return nil }
func (f *fakePersist) SaveTrade(botID, symbol, side string, price, qty, fee float64, orderID string, ts time.Time) error {
	f.savedTrades++
	return nil
}
func (f *fakePersist) Audit(actor, action, detail string, ts time.Time) error {
	f.audits++
	f.lastAction = action
	f.lastDetail = detail
	return nil
}
func (f *fakePersist) SaveEquity(botID string, ts time.Time, netWorth, realized, unrealized, drawdown float64) error {
	f.equities++
	return nil
}

func TestPersistenceHooks(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	m.SetMode("testnet")

	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if fp.savedBots != 1 {
		t.Errorf("SaveBot called %d times, want 1", fp.savedBots)
	}

	broker.events = []strategy.OrderEvent{{OrderID: "o1", Status: exchange.OrderStatusFilled}}
	m.SyncOnce(context.Background())
	if fp.savedTrades != 1 {
		t.Errorf("SaveTrade called %d times, want 1", fp.savedTrades)
	}

	if err := m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if fp.savedBots != 2 {
		t.Errorf("SaveBot called %d times, want 2 (start + stopped archive)", fp.savedBots)
	}
	if fp.deletedBots != 0 {
		t.Errorf("DeleteBot called %d times, want 0 (bot is archived, not deleted)", fp.deletedBots)
	}
}

func TestGuardrailMaxBots(t *testing.T) {
	m := newMgr(1000, 10)
	m.SetLimits(RiskLimits{MaxBots: 1})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), req("BTCUSDT", 100, 0)); err == nil {
		t.Fatal("expected max-bots guardrail error")
	}
}

func TestGuardrailPerBotBudget(t *testing.T) {
	m := newMgr(1000, 10)
	m.SetLimits(RiskLimits{MaxPerBotBudget: 200})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 300, 0)); err == nil {
		t.Fatal("expected per-bot budget guardrail error")
	}
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatalf("budget within limit should be allowed: %v", err)
	}
}

func TestGuardrailTotalPct(t *testing.T) {
	m := newMgr(1000, 10)
	m.SetLimits(RiskLimits{MaxTotalBudgetPct: 0.5}) // cap 500
	if _, err := m.Start(context.Background(), req("ETHUSDT", 400, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), req("BTCUSDT", 200, 0)); err == nil {
		t.Fatal("expected total-pct guardrail error")
	}
}

func TestKillSwitch(t *testing.T) {
	m := newMgr(1000, 10)
	m.Halt()
	if !m.Halted() {
		t.Fatal("expected halted")
	}
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err == nil {
		t.Fatal("start should be blocked while halted")
	}
	m.Resume()
	if m.Halted() {
		t.Fatal("expected resumed")
	}
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatalf("start should be allowed after resume: %v", err)
	}
}

func TestEmergencyStopHalts(t *testing.T) {
	m := newMgr(1000, 10)
	_, _ = m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err := m.EmergencyStop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !m.Halted() || len(m.List()) != 0 {
		t.Fatalf("emergency stop must halt and stop all: halted=%v bots=%d", m.Halted(), len(m.List()))
	}
}

func TestAuditOnActions(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)

	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if fp.audits < 1 {
		t.Error("start should be audited")
	}
	m.Halt()
	if fp.audits < 2 {
		t.Error("halt should be audited")
	}
	_ = m.Stop(context.Background(), id)
	if fp.audits < 3 {
		t.Error("stop should be audited")
	}
}

func TestStartWithProvidedIDAndSeqBump(t *testing.T) {
	m := newMgr(1000, 10)
	r := req("ETHUSDT", 100, 0)
	r.ID = "bot-5"
	id, err := m.Start(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if id != "bot-5" {
		t.Fatalf("id = %q, want bot-5", id)
	}
	if _, ok := m.Get("bot-5"); !ok {
		t.Fatal("restored bot not tracked")
	}

	// next auto id must be above the restored one
	id2, err := m.Start(context.Background(), req("BTCUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if id2 != "bot-6" {
		t.Fatalf("next id = %q, want bot-6", id2)
	}
}

func TestGuardrailPairExposure(t *testing.T) {
	m := newMgr(1000, 10)
	m.SetLimits(RiskLimits{MaxPairExposure: 150})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err == nil {
		t.Fatal("expected pair-exposure limit error")
	}
	// different symbol is fine
	if _, err := m.Start(context.Background(), req("BTCUSDT", 100, 0)); err != nil {
		t.Fatalf("other symbol should be allowed: %v", err)
	}
}

func TestEquitySnapshotsWritten(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	// set a market price via one tick so equity snapshots are written
	rec, _ := m.Get(id)
	if err := rec.Bot.TickOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.SyncOnce(context.Background())
	if fp.equities < 1 {
		t.Fatalf("expected equity snapshot, got %d", fp.equities)
	}
}

func TestGlobalDrawdownBreaker(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	m.SetLimits(RiskLimits{GlobalMaxDrawdownPct: 10})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatal(err)
	}
	// Force a high peak so current net worth looks like a big drawdown.
	m.mu.Lock()
	m.peakNetWorth = 1e9
	m.mu.Unlock()

	m.SyncOnce(context.Background())

	if !m.Halted() {
		t.Fatal("expected breaker to halt trading")
	}
	if len(m.List()) != 0 {
		t.Fatal("expected breaker to stop all bots")
	}
}

func TestUpdateBotParams(t *testing.T) {
	broker := &fakeFillBroker{}
	strat := &testStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Update(context.Background(), id, map[string]any{"priceRange": 50.0}, 2000, time.Hour); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if _, ok := m.Get(id); !ok {
		t.Fatal("bot should still exist after update")
	}
}

func TestPortfolio(t *testing.T) {
	m := newMgr(1000, 10)
	if _, err := m.Start(context.Background(), req("ETHUSDT", 500, 1)); err != nil {
		t.Fatal(err)
	}
	p := m.Portfolio()
	if p.Bots != 1 {
		t.Fatalf("bots = %d, want 1", p.Bots)
	}
	if p.TotalNetWorth <= 0 {
		t.Fatalf("net worth = %v", p.TotalNetWorth)
	}
}

func TestStopAbsorbsLedgerBalances(t *testing.T) {
	m := newMgr(1000, 10)
	id, err := m.Start(context.Background(), req("ETHUSDT", 400, 1))
	if err != nil {
		t.Fatal(err)
	}
	rec := m.bots[id]
	// Simulate a filled buy within the bot's budget.
	if err := rec.Ledger.LockQuote(100); err != nil {
		t.Fatal(err)
	}
	if err := rec.Ledger.FillBuy(50, 2, 0.05); err != nil {
		t.Fatal(err)
	}
	qBefore, bBefore := m.ExpectedBalances()
	if qBefore != 899.95 || bBefore != 12 {
		t.Fatalf("expected before stop = (%v,%v), want (899.95,12)", qBefore, bBefore)
	}

	if err := m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	qAfter, bAfter := m.ExpectedBalances()
	if qAfter != qBefore || bAfter != bBefore {
		t.Fatalf("expected after stop = (%v,%v), want (%v,%v)", qAfter, bAfter, qBefore, bBefore)
	}
	if got := m.AvailableQuote(); got != 899.95 {
		t.Fatalf("available quote after stop = %v, want 899.95", got)
	}
	if got := m.AvailableBase(); got != 12 {
		t.Fatalf("available base after stop = %v, want 12", got)
	}
}

type blockingCancelStrategy struct {
	testStrategy
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCancelStrategy) CancelAll(ctx context.Context) error {
	close(b.entered)
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return nil
}

func TestExpectedBalancesContinuousDuringStop(t *testing.T) {
	st := &blockingCancelStrategy{entered: make(chan struct{}), release: make(chan struct{})}
	m := New(
		1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(_ string, _ strategy.Broker) (strategy.Strategy, error) { return st, nil },
	)
	id, err := m.Start(context.Background(), req("ETHUSDT", 400, 1))
	if err != nil {
		t.Fatal(err)
	}
	q0, b0 := m.ExpectedBalances()

	done := make(chan error, 1)
	go func() { done <- m.Stop(context.Background(), id) }()
	select {
	case <-st.entered:
	case <-time.After(time.Second):
		t.Fatal("Stop did not reach CancelAll")
	}

	// While Stop is in flight, the bot's ledger must still be included.
	q, b := m.ExpectedBalances()
	if q != q0 || b != b0 {
		t.Fatalf("expected during stop = (%v,%v), want (%v,%v)", q, b, q0, b0)
	}

	close(st.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	q, b = m.ExpectedBalances()
	if q != q0 || b != b0 {
		t.Fatalf("expected after stop = (%v,%v), want (%v,%v)", q, b, q0, b0)
	}
	if m.AvailableQuote() != 1000 || m.AvailableBase() != 10 {
		t.Fatalf("available after stop = (%v,%v), want (1000,10)", m.AvailableQuote(), m.AvailableBase())
	}
}

func TestExpectedBalances(t *testing.T) {
	m := newMgr(1000, 10)
	if _, err := m.Start(context.Background(), req("ETHUSDT", 400, 2)); err != nil {
		t.Fatal(err)
	}
	q, b := m.ExpectedBalances()
	if q != 1000 {
		t.Errorf("expected quote = %v, want 1000", q)
	}
	if b != 10 {
		t.Errorf("expected base = %v, want 10", b)
	}
}

func TestStatusSnapshot(t *testing.T) {
	m := newMgr(1000, 10)
	m.SetLimits(RiskLimits{MaxBots: 3, MaxTotalBudgetPct: 0.5})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 400, 1)); err != nil {
		t.Fatal(err)
	}
	m.Halt()
	st := m.Status()
	if !st.Halted || st.Bots != 1 || st.Limits.MaxBots != 3 {
		t.Fatalf("status = %+v", st)
	}
	if st.TotalQuote != 1000 || st.ReservedQuote != 400 || st.TotalBudgetPct != 40 {
		t.Fatalf("budget fields wrong: %+v", st)
	}
	if st.Portfolio.TotalNetWorth <= 0 {
		t.Fatalf("portfolio missing: %+v", st)
	}
}

type eventStrategy struct {
	testStrategy
	events []strategy.ProtectionEvent
}

func (e *eventStrategy) DrainEvents() []strategy.ProtectionEvent {
	out := e.events
	e.events = nil
	return out
}

func TestProtectionEventsAuditedAndPublished(t *testing.T) {
	strat := &eventStrategy{events: []strategy.ProtectionEvent{{
		Type: "grid.paused", Reason: "max_shifts", Price: 1500, PausePrice: 1500,
		Drawdown: 120, MaxLoss: 100, ShiftsUsed: 2, MaxShifts: 2,
		Time: time.Date(2026, 12, 20, 1, 2, 3, 0, time.UTC),
	}}}
	m := New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	var gotType string
	var gotData map[string]any
	m.SetEventSink(func(eventType string, data map[string]any) {
		gotType = eventType
		gotData = data
	})
	var alertSev, alertType, alertMsg string
	m.SetAlertSink(func(severity, typ, message string) {
		alertSev, alertType, alertMsg = severity, typ, message
	})
	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	startAudits := fp.audits
	m.SyncOnce(context.Background())
	if fp.audits != startAudits+1 {
		t.Fatalf("audits = %d, want %d (protection event audited once)", fp.audits, startAudits+1)
	}
	if fp.lastAction != "grid.paused" || !strings.Contains(fp.lastDetail, id) || !strings.Contains(fp.lastDetail, "reason=max_shifts") {
		t.Fatalf("audit action=%q detail=%q", fp.lastAction, fp.lastDetail)
	}
	if gotType != "grid.paused" {
		t.Fatalf("published event type = %q", gotType)
	}
	if gotData["bot"] != id || gotData["symbol"] != "ETHUSDT" || gotData["reason"] != "max_shifts" {
		t.Fatalf("published data = %+v", gotData)
	}
	if alertSev != "critical" || alertType != "grid.paused" || !strings.Contains(alertMsg, id) {
		t.Fatalf("alert = %q %q %q", alertSev, alertType, alertMsg)
	}
	// Events are drained: the next sync does not duplicate them.
	m.SyncOnce(context.Background())
	if fp.audits != startAudits+1 {
		t.Fatalf("event duplicated on next sync: audits=%d", fp.audits)
	}
}

func newMultiMgr(bases map[string]float64) *Manager {
	return NewWithBaseAssets(1000, bases,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(_ string, _ strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
}

func TestMultiAssetBaseBudgetsAreIndependent(t *testing.T) {
	m := newMultiMgr(map[string]float64{"ETH": 1.0, "BTC": 0.5})
	ethID, err := m.Start(context.Background(), StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, BudgetBase: 0.6, Interval: time.Hour, StartPrice: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	btcID, err := m.Start(context.Background(), StartRequest{
		Symbol: "BTCUSDT", Strategy: "test", BudgetQuote: 200, BudgetBase: 0.4, Interval: time.Hour, StartPrice: 40000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.AvailableBaseAsset("ETH"); !approxFloat(got, 0.4) {
		t.Fatalf("available ETH = %v, want 0.4", got)
	}
	if got := m.AvailableBaseAsset("BTC"); !approxFloat(got, 0.1) {
		t.Fatalf("available BTC = %v, want 0.1", got)
	}
	// Insufficient BTC must not be satisfied from ETH.
	if _, err := m.Start(context.Background(), StartRequest{
		Symbol: "BTCUSDT", Strategy: "test", BudgetQuote: 10, BudgetBase: 0.2, Interval: time.Hour, StartPrice: 40000,
	}); err == nil || !strings.Contains(err.Error(), "BTC") {
		t.Fatalf("expected BTC insufficient error, got %v", err)
	}
	if _, err := m.Start(context.Background(), StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 10, BudgetBase: 0.5, Interval: time.Hour, StartPrice: 2000,
	}); err == nil {
		t.Fatal("expected ETH insufficient error")
	}
	recs := m.List()
	if len(recs) != 2 {
		t.Fatalf("bots = %d, want 2", len(recs))
	}
	for _, r := range recs {
		if r.Symbol == "ETHUSDT" && r.BaseAsset != "ETH" {
			t.Fatalf("ETH record BaseAsset = %q", r.BaseAsset)
		}
		if r.Symbol == "BTCUSDT" && r.BaseAsset != "BTC" {
			t.Fatalf("BTC record BaseAsset = %q", r.BaseAsset)
		}
	}
	q, bases := m.ExpectedAssetBalances()
	if !approxFloat(q, 1000) {
		t.Fatalf("expected total quote = 1000 (free 700 + bot budgets 300), got %v", q)
	}
	if !approxFloat(bases["ETH"], 1.0) || !approxFloat(bases["BTC"], 0.5) {
		t.Fatalf("expected base balances ETH=1 BTC=0.5, got %+v", bases)
	}
	reserved := m.ReservedBases()
	if !approxFloat(reserved["ETH"], 0.6) || !approxFloat(reserved["BTC"], 0.4) {
		t.Fatalf("reserved bases = %+v", reserved)
	}
	balances := m.BaseBalances()
	if len(balances) != 2 || balances[0].Asset != "BTC" || balances[1].Asset != "ETH" {
		t.Fatalf("base balances = %+v", balances)
	}
	// Stopping the BTC bot absorbs its 0.4 BTC back without touching ETH.
	if err := m.Stop(context.Background(), btcID); err != nil {
		t.Fatal(err)
	}
	if got := m.AvailableBaseAsset("BTC"); !approxFloat(got, 0.5) {
		t.Fatalf("available BTC after stop = %v, want 0.5", got)
	}
	if got := m.AvailableBaseAsset("ETH"); !approxFloat(got, 0.4) {
		t.Fatalf("available ETH changed = %v, want 0.4", got)
	}
	if err := m.Stop(context.Background(), ethID); err != nil {
		t.Fatal(err)
	}
	_, bases = m.ExpectedAssetBalances()
	if !approxFloat(bases["ETH"], 1.0) || !approxFloat(bases["BTC"], 0.5) {
		t.Fatalf("bases after stop all = %+v", bases)
	}
}

func approxFloat(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

type recenterStrategy struct {
	testStrategy
	price  float64
	events []strategy.ProtectionEvent
}

func (r *recenterStrategy) Recenter(_ context.Context, price float64) error {
	r.price = price
	r.events = append(r.events, strategy.ProtectionEvent{
		Type: "grid.recentered", Reason: "manual", Price: price, Center: price,
		Time: time.Now(),
	})
	return nil
}

func (r *recenterStrategy) DrainEvents() []strategy.ProtectionEvent {
	out := r.events
	r.events = nil
	return out
}

func TestManagerRecenterAuditsAndPublishes(t *testing.T) {
	strat := &recenterStrategy{}
	m := New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	var published string
	m.SetEventSink(func(eventType string, data map[string]any) { published = eventType })
	id, err := m.Start(context.Background(), req("ETHUSDT", 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Recenter(context.Background(), id); err != nil {
		t.Fatalf("Recenter failed: %v", err)
	}
	if strat.price != 2000 {
		t.Fatalf("recenter price = %v, want current market price 2000", strat.price)
	}
	if fp.lastAction != "grid.recentered" || !strings.Contains(fp.lastDetail, id) {
		t.Fatalf("audit action=%q detail=%q", fp.lastAction, fp.lastDetail)
	}
	if published != "grid.recentered" {
		t.Fatalf("published = %q", published)
	}
	if err := m.Recenter(context.Background(), "missing"); err == nil {
		t.Fatal("expected error for unknown bot")
	}
}

type marketBroker struct {
	price float64
	fee   float64
	mu    sync.Mutex
}

func (b *marketBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "lim-1", nil
}
func (b *marketBroker) Cancel(context.Context, string) error { return nil }
func (b *marketBroker) Filters() exchange.SymbolFilters {
	return exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.0001, MinNotional: 1}
}
func (b *marketBroker) PlaceMarket(_ context.Context, side exchange.OrderSide, qty float64) (strategy.MarketOrder, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fee = b.price * qty * 0.001
	return strategy.MarketOrder{OrderID: "mkt-1", Price: b.price, Qty: qty, Fee: b.fee}, nil
}

type reconfStrat struct {
	testStrategy
	params map[string]any
}

func (r *reconfStrat) Reconfigure(_ context.Context, params map[string]any) error {
	r.params = params
	return nil
}

func TestHaltReasonWhitelistAndUpdateHot(t *testing.T) {
	strat := &reconfStrat{}
	m := New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	m.SetSymbols([]string{"ETHUSDT"})
	m.HaltWithReason("global_drawdown", "dd 20% > 15%", "system", map[string]any{"drawdownPct": 20.0})
	if _, err := m.Start(context.Background(), StartRequest{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, StartPrice: 2000, Interval: time.Hour}); err == nil || !strings.Contains(err.Error(), "global_drawdown") {
		t.Fatalf("expected halt reason in start error, got %v", err)
	}
	h := m.HaltStatus()
	if !h.Halted || h.Reason != "global_drawdown" || h.Actor != "system" || h.Values["drawdownPct"] != 20.0 {
		t.Fatalf("halt info = %+v", h)
	}
	m.ResumeWithReason("operator", "checked")
	if m.Halted() || m.HaltStatus().Halted {
		t.Fatal("resume should clear halt")
	}
	if _, err := m.Start(context.Background(), StartRequest{Symbol: "SOLUSDT", Strategy: "test", BudgetQuote: 10, StartPrice: 100, Interval: time.Hour}); err == nil || !strings.Contains(err.Error(), "not tradable") {
		t.Fatalf("expected whitelist error, got %v", err)
	}
	id, err := m.Start(context.Background(), StartRequest{Symbol: "ETHUSDT", Strategy: "test", Params: map[string]any{"a": 1.0}, BudgetQuote: 100, StartPrice: 2000, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := m.Get(id)
	if rec.RunID == "" || !strings.HasPrefix(rec.RunID, "run-") {
		t.Fatalf("run id = %q", rec.RunID)
	}
	if err := m.UpdateHot(context.Background(), id, map[string]any{"a": 2.0}, 2000, time.Hour, false); err != nil {
		t.Fatalf("UpdateHot: %v", err)
	}
	rec2, _ := m.Get(id)
	if rec2.Bot != rec.Bot || rec2.RunID != rec.RunID || strat.params["a"] != 2.0 {
		t.Fatalf("hot update should preserve bot/run and update params: %+v params=%+v", rec2, strat.params)
	}
	// Second bot gets a distinct run id; stopping does not reuse it.
	m.Stop(context.Background(), id)
	id2, err := m.Start(context.Background(), StartRequest{Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, StartPrice: 2000, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rec3, _ := m.Get(id2)
	if rec3.RunID == rec.RunID || rec3.ID == rec.ID {
		t.Fatalf("run id reused: %q/%q", rec.RunID, rec3.RunID)
	}
	fp.lastAction = ""
}

func TestFlattenBotAndRiskStopLoss(t *testing.T) {
	price := 2000.0
	broker := &marketBroker{price: 2000}
	m := New(1000, 1,
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: price}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	fp := &fakePersist{}
	m.SetPersistence(fp)
	id, err := m.Start(context.Background(), StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, BudgetBase: 0.1,
		Interval: time.Hour, StartPrice: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.FlattenBot(context.Background(), id)
	if err != nil {
		t.Fatalf("FlattenBot: %v", err)
	}
	if !res.Stopped || res.Qty != 0.1 || res.Price != 2000 || res.Fee <= 0 || res.RealizedNet != res.RealizedGross-res.Fee {
		t.Fatalf("flatten result = %+v", res)
	}
	if len(m.List()) != 0 {
		t.Fatal("flattened bot should be removed/stopped")
	}
	if fp.lastAction != "bot.flattened" {
		t.Fatalf("audit action = %q", fp.lastAction)
	}

	// Risk policy: stop-loss on an open position.
	id2, err := m.Start(context.Background(), StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, BudgetBase: 0.1,
		Interval: time.Hour, StartPrice: 2000,
		Params: map[string]any{"riskStopLossPct": 5.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	price = 1850 // -7.5% from avg entry -> breach
	broker.price = 1850
	if recRisk, ok := m.Get(id2); ok {
		_ = recRisk.Bot.TickOnce(context.Background())
	}
	m.SyncOnce(context.Background())
	if len(m.List()) != 0 {
		t.Fatalf("risk stop-loss should flatten/stop bot %s, still %d", id2, len(m.List()))
	}
	if fp.lastAction != "risk.bot_stop_loss" {
		t.Fatalf("expected risk audit, got %q", fp.lastAction)
	}
}

func TestAllocateBase(t *testing.T) {
	broker := &marketBroker{price: 2000}
	m := NewWithBaseAssets(1000, map[string]float64{"ETH": 0},
		func(string) strategy.Broker { return broker },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	m.SetSymbols([]string{"ETHUSDT"})
	fp := &fakePersist{}
	m.SetPersistence(fp)
	res, err := m.AllocateBase(context.Background(), "ETHUSDT", 200)
	if err != nil {
		t.Fatalf("AllocateBase: %v", err)
	}
	if res.Qty != 0.1 || res.Price != 2000 || res.Fee <= 0 {
		t.Fatalf("allocation = %+v", res)
	}
	if got := m.AvailableBaseAsset("ETH"); got < 0.0999 || got > 0.1001 {
		t.Fatalf("available ETH = %v", got)
	}
	if got := m.AvailableQuote(); got > 800 || got < 798 {
		t.Fatalf("available quote = %v", got)
	}
	if fp.lastAction != "base.allocated" {
		t.Fatalf("audit = %q", fp.lastAction)
	}
}

func TestGlobalDrawdownIgnoresStoppedAndResizedBots(t *testing.T) {
	m := New(1000, 0,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	m.SetLimits(RiskLimits{GlobalMaxDrawdownPct: 10})
	id, err := m.Start(context.Background(), req("ETHUSDT", 500, 0))
	if err != nil {
		t.Fatal(err)
	}
	m.SyncOnce(context.Background())
	first := m.Status()
	if first.Halted || !first.GlobalEquity.Priced || math.Abs(first.GlobalEquity.Total-1000) > 1e-6 {
		t.Fatalf("initial global equity/status = %+v", first)
	}
	peak := first.PeakNetWorth
	if math.Abs(peak-1000) > 1e-6 {
		t.Fatalf("peak = %v, want 1000", peak)
	}
	// Status is read-only and must not move the peak.
	for i := 0; i < 3; i++ {
		_ = m.Status()
	}
	if got := m.Status().PeakNetWorth; math.Abs(got-peak) > 1e-9 {
		t.Fatalf("status mutated peak: %v -> %v", peak, got)
	}

	// Stop the larger bot, then start a smaller one: total managed equity is
	// continuous (unallocated funds are counted), so this is not a drawdown.
	if err := m.Stop(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), req("ETHUSDT", 100, 0)); err != nil {
		t.Fatal(err)
	}
	m.SyncOnce(context.Background())
	st := m.Status()
	if st.Halted {
		t.Fatalf("false drawdown halt after bot resize: %+v", st)
	}
	if math.Abs(st.GlobalEquity.Total-1000) > 1e-6 || st.DrawdownPct > 1e-6 {
		t.Fatalf("equity should stay continuous: equity=%.4f drawdown=%.4f", st.GlobalEquity.Total, st.DrawdownPct)
	}
}

func TestGlobalDrawdownTrueLossHaltsAndResumeRebases(t *testing.T) {
	m := New(1000, 0,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	m.SetLimits(RiskLimits{GlobalMaxDrawdownPct: 10})
	if _, err := m.Start(context.Background(), req("ETHUSDT", 500, 0)); err != nil {
		t.Fatal(err)
	}
	m.SyncOnce(context.Background())
	m.mu.Lock()
	m.totalQuote -= 200 // simulate a 200 USDT realized/unallocated loss
	m.mu.Unlock()
	m.SyncOnce(context.Background())
	if !m.Halted() {
		t.Fatal("expected real global drawdown to halt trading")
	}
	h := m.HaltStatus()
	if h.Reason != "global_drawdown" {
		t.Fatalf("halt reason = %q", h.Reason)
	}
	if got, _ := h.Values["equity"].(float64); math.Abs(got-800) > 1e-6 {
		t.Fatalf("halt equity = %v, want 800", h.Values["equity"])
	}
	if len(m.List()) != 0 {
		t.Fatal("expected all bots stopped after drawdown halt")
	}
	// Resume rebases the peak to current managed equity; the next sync must not
	// immediately re-halt while equity stays at the new baseline.
	m.ResumeWithReason("operator", "checked")
	if m.Halted() {
		t.Fatal("resume did not clear halt")
	}
	if got := m.Status().PeakNetWorth; math.Abs(got-800) > 1e-6 {
		t.Fatalf("peak after resume = %v, want 800", got)
	}
	m.SyncOnce(context.Background())
	if m.Halted() {
		t.Fatal("resume was immediately re-halted on unchanged equity")
	}
}

func TestGlobalDrawdownSkipsUnpricedBase(t *testing.T) {
	m := NewWithBaseAssets(1000, map[string]float64{"ETH": 1},
		func(string) strategy.Broker { return noopBroker{} },
		nil,
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	m.SetLimits(RiskLimits{GlobalMaxDrawdownPct: 10})
	m.mu.Lock()
	m.peakNetWorth = 1e9
	m.mu.Unlock()
	m.SyncOnce(context.Background())
	if m.Halted() {
		t.Fatal("unpriced base must not trigger a drawdown halt")
	}
	ge := m.Status().GlobalEquity
	if ge.Priced || len(ge.Unpriced) != 1 || ge.Unpriced[0] != "ETH" {
		t.Fatalf("expected ETH to be marked unpriced: %+v", ge)
	}
}
