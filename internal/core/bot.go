package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

// MarketFunc supplies the latest market snapshot to the bot loop.
type MarketFunc func(ctx context.Context) (strategy.Market, error)

// Status is a point-in-time view of a bot.
type Status struct {
	ID        string
	Running   bool
	Ticks     int64
	LastError string
}

// Bot is a single trading bot: a strategy driven by a loop, backed by an
// isolated ledger.
type Bot struct {
	ID       string
	strategy strategy.Strategy
	ledger   *wallet.Ledger
	interval time.Duration
	market   MarketFunc

	mu      sync.Mutex
	running bool
	ticks   int64
	lastErr error
	price   float64

	stop chan struct{}
	done chan struct{}
}

func New(id string, s strategy.Strategy, l *wallet.Ledger, interval time.Duration, market MarketFunc) *Bot {
	return &Bot{
		ID:       id,
		strategy: s,
		ledger:   l,
		interval: interval,
		market:   market,
	}
}

// Start initializes the strategy and launches the tick loop.
func (b *Bot) Start(ctx context.Context, init strategy.Market, params map[string]any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return errors.New("bot already running")
	}
	if err := b.strategy.Init(ctx, init, params, b.ledger); err != nil {
		return err
	}
	if init.Price > 0 {
		b.price = init.Price
	}
	b.running = true
	b.stop = make(chan struct{})
	b.done = make(chan struct{})
	go b.loop(ctx)
	return nil
}

func (b *Bot) loop(ctx context.Context) {
	defer close(b.done)
	ticker := time.NewTicker(b.interval)
	defer ticker.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.runTick(ctx)
		}
	}
}

func (b *Bot) runTick(ctx context.Context) {
	m, err := b.market(ctx)
	if err != nil {
		b.setError(err)
		return
	}
	b.setPrice(m.Price)
	if err := b.strategy.OnTick(ctx, m); err != nil {
		b.setError(err)
		return
	}
	b.mu.Lock()
	b.ticks++
	b.mu.Unlock()
}

// TickOnce performs a single synchronous tick (useful for tests and manual
// stepping).
func (b *Bot) TickOnce(ctx context.Context) error {
	m, err := b.market(ctx)
	if err != nil {
		b.setError(err)
		return err
	}
	b.setPrice(m.Price)
	if err := b.strategy.OnTick(ctx, m); err != nil {
		b.setError(err)
		return err
	}
	b.mu.Lock()
	b.ticks++
	b.mu.Unlock()
	return nil
}

// OnFill routes a fill to the strategy.
func (b *Bot) OnFill(ctx context.Context, f strategy.Fill) error {
	return b.strategy.OnFill(ctx, f)
}

// OnCancel notifies the strategy (if it supports cancellations) that an order
// was cancelled/expired/rejected.
func (b *Bot) OnCancel(ctx context.Context, orderID string) {
	if ch, ok := b.strategy.(strategy.CancelHandler); ok {
		ch.OnCancel(ctx, orderID)
	}
}

// Stop stops the loop. It is safe to call multiple times.
func (b *Bot) Stop(ctx context.Context) error {
	b.mu.Lock()
	if !b.running {
		b.mu.Unlock()
		return nil
	}
	b.running = false
	close(b.stop)
	done := b.done
	b.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	// Cancel any orders the strategy still has open so nothing is left orphaned.
	if ca, ok := b.strategy.(strategy.CancelAller); ok {
		_ = ca.CancelAll(ctx)
	}
	return nil
}

func (b *Bot) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := Status{ID: b.ID, Running: b.running, Ticks: b.ticks}
	if b.lastErr != nil {
		s.LastError = b.lastErr.Error()
	}
	return s
}

func (b *Bot) setError(err error) {
	b.mu.Lock()
	b.lastErr = err
	b.mu.Unlock()
}

func (b *Bot) setPrice(p float64) {
	b.mu.Lock()
	if p > 0 {
		b.price = p
	}
	b.mu.Unlock()
}

// MarketPrice returns the last observed market price (0 if none yet).
func (b *Bot) MarketPrice() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.price
}

// Ledger exposes the bot's isolated ledger (read-only use recommended).
func (b *Bot) Ledger() *wallet.Ledger { return b.ledger }

// State returns the strategy's current state snapshot.
func (b *Bot) State() any {
	b.mu.Lock()
	s := b.strategy
	b.mu.Unlock()
	return s.State()
}

// Describe returns a short plain-language description of what the strategy is
// doing right now (falls back to strategy name when not supported).
func (b *Bot) Describe() string {
	b.mu.Lock()
	s := b.strategy
	b.mu.Unlock()
	if d, ok := s.(strategy.Describer); ok {
		return d.Describe()
	}
	return "Running " + s.Name() + " strategy."
}

// Recenter asks the strategy (if it supports protection control) to cancel its
// orders and restart centered at price.
func (b *Bot) Recenter(ctx context.Context, price float64) error {
	b.mu.Lock()
	s := b.strategy
	b.mu.Unlock()
	if pc, ok := s.(strategy.ProtectionController); ok {
		return pc.Recenter(ctx, price)
	}
	return errors.New("strategy does not support recentering")
}

// DrainEvents returns pending protection events from the strategy (empty when
// the strategy does not report events).
func (b *Bot) DrainEvents() []strategy.ProtectionEvent {
	b.mu.Lock()
	s := b.strategy
	b.mu.Unlock()
	if r, ok := s.(strategy.ProtectionReporter); ok {
		return r.DrainEvents()
	}
	return nil
}
