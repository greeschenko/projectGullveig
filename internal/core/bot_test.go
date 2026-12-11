package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

type mockStrategy struct {
	initErr    error
	tickErr    error
	initCalled bool
	initParams map[string]any
	ticks      int64
	fills      int64
	tickCh     chan struct{}
	cancels    int64
	cancelAlls int64
}

func (m *mockStrategy) Name() string { return "mock" }

func (m *mockStrategy) Init(_ context.Context, _ strategy.Market, params map[string]any, _ *wallet.Ledger) error {
	m.initCalled = true
	m.initParams = params
	return m.initErr
}

func (m *mockStrategy) OnTick(_ context.Context, _ strategy.Market) error {
	atomic.AddInt64(&m.ticks, 1)
	if m.tickCh != nil {
		select {
		case m.tickCh <- struct{}{}:
		default:
		}
	}
	return m.tickErr
}

func (m *mockStrategy) OnFill(_ context.Context, _ strategy.Fill) error {
	atomic.AddInt64(&m.fills, 1)
	return nil
}

func (m *mockStrategy) OnCancel(_ context.Context, _ string) {
	atomic.AddInt64(&m.cancels, 1)
}

func (m *mockStrategy) CancelAll(_ context.Context) error {
	atomic.AddInt64(&m.cancelAlls, 1)
	return nil
}

func (m *mockStrategy) State() any { return nil }

func fixedMarket(_ context.Context) (strategy.Market, error) {
	return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
}

func TestBotStartAndTickOnce(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)

	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, map[string]any{"x": 1}); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !ms.initCalled {
		t.Error("strategy Init was not called")
	}

	if err := b.TickOnce(context.Background()); err != nil {
		t.Fatalf("TickOnce failed: %v", err)
	}
	if err := b.TickOnce(context.Background()); err != nil {
		t.Fatalf("TickOnce failed: %v", err)
	}
	if got := atomic.LoadInt64(&ms.ticks); got != 2 {
		t.Errorf("ticks = %d, want 2", got)
	}

	if err := b.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestBotStartInitError(t *testing.T) {
	ms := &mockStrategy{initErr: errors.New("init boom")}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)

	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err == nil {
		t.Fatal("expected Start error from strategy Init")
	}
	if b.Status().Running {
		t.Error("bot should not be running after init error")
	}
}

func TestBotLoopTicks(t *testing.T) {
	ms := &mockStrategy{tickCh: make(chan struct{}, 1)}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, 5*time.Millisecond, fixedMarket)

	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	select {
	case <-ms.tickCh:
	case <-time.After(time.Second):
		t.Fatal("loop did not tick within 1s")
	}
	if err := b.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if b.Status().Running {
		t.Error("bot should be stopped")
	}
}

func TestBotTickOnceMarketError(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, func(context.Context) (strategy.Market, error) {
		return strategy.Market{}, errors.New("market boom")
	})
	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.TickOnce(context.Background()); err == nil {
		t.Fatal("expected market error")
	}
	if atomic.LoadInt64(&ms.ticks) != 0 {
		t.Error("strategy OnTick should not run on market error")
	}
	_ = b.Stop(context.Background())
}

func TestBotStopIdempotent(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)
	_ = b.Start(context.Background(), strategy.Market{Price: 2000}, nil)
	if err := b.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := b.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop should be nil, got %v", err)
	}
}

func TestBotOnFillRoutes(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)
	_ = b.Start(context.Background(), strategy.Market{Price: 2000}, nil)
	if err := b.OnFill(context.Background(), strategy.Fill{}); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt64(&ms.fills) != 1 {
		t.Error("fill not routed to strategy")
	}
	_ = b.Stop(context.Background())
}

func TestBotOnCancelRoutes(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)
	_ = b.Start(context.Background(), strategy.Market{Price: 2000}, nil)
	b.OnCancel(context.Background(), "order-1")
	if atomic.LoadInt64(&ms.cancels) != 1 {
		t.Error("cancel not routed to strategy")
	}
	_ = b.Stop(context.Background())
}

func TestBotDoubleStart(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)
	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err == nil {
		t.Fatal("expected error on double start")
	}
	_ = b.Stop(context.Background())
}

func TestBotStopCancelsAllOrders(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, fixedMarket)
	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt64(&ms.cancelAlls) != 1 {
		t.Fatalf("CancelAll called %d times, want 1", ms.cancelAlls)
	}
}

func TestBotTracksMarketPrice(t *testing.T) {
	ms := &mockStrategy{}
	l := wallet.New(1000, 1, 2000)
	b := New("bot-1", ms, l, time.Hour, func(context.Context) (strategy.Market, error) {
		return strategy.Market{Symbol: "ETHUSDT", Price: 1234}, nil
	})
	if err := b.Start(context.Background(), strategy.Market{Price: 2000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.TickOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b.MarketPrice() != 1234 {
		t.Fatalf("market price = %v, want 1234", b.MarketPrice())
	}
	_ = b.Stop(context.Background())
}
