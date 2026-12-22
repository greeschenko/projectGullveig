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

// TickRecord is a bounded debug entry for one bot tick.
type TickRecord struct {
	Time      time.Time      `json:"time"`
	Price     float64        `json:"price"`
	Error     string         `json:"error,omitempty"`
	Telemetry map[string]any `json:"telemetry,omitempty"`
}

const maxTickLog = 200

// Status is a point-in-time view of a bot.
type Status struct {
	ID          string
	Running     bool
	Ticks       int64
	LastError   string
	StartedAt   time.Time
	LastTickAt  time.Time
	LastErrorAt time.Time
}

// Bot is a single trading bot: a strategy driven by a loop, backed by an
// isolated ledger.
type Bot struct {
	ID       string
	strategy strategy.Strategy
	ledger   *wallet.Ledger
	interval time.Duration
	market   MarketFunc

	mu         sync.Mutex
	running    bool
	ticks      int64
	lastErr    error
	lastErrAt  time.Time
	price      float64
	startedAt  time.Time
	lastTickAt time.Time
	tickLog    []TickRecord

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
	b.startedAt = time.Now().UTC()
	b.lastTickAt = b.startedAt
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
		b.recordTick(0, err)
		return
	}
	b.setPrice(m.Price)
	if err := b.strategy.OnTick(ctx, m); err != nil {
		b.setError(err)
		b.recordTick(m.Price, err)
		return
	}
	b.recordTick(m.Price, nil)
}

// TickOnce performs a single synchronous tick (useful for tests and manual
// stepping).
func (b *Bot) TickOnce(ctx context.Context) error {
	m, err := b.market(ctx)
	if err != nil {
		b.setError(err)
		b.recordTick(0, err)
		return err
	}
	b.setPrice(m.Price)
	if err := b.strategy.OnTick(ctx, m); err != nil {
		b.setError(err)
		b.recordTick(m.Price, err)
		return err
	}
	b.recordTick(m.Price, nil)
	return nil
}

func (b *Bot) recordTick(price float64, tickErr error) {
	now := time.Now().UTC()
	tel := map[string]any{}
	b.mu.Lock()
	strat := b.strategy
	b.mu.Unlock()
	if tp, ok := strat.(strategy.TelemetryProvider); ok {
		for k, v := range tp.Telemetry() {
			tel[k] = v
		}
	}
	rec := TickRecord{Time: now, Price: price, Telemetry: tel}
	if tickErr != nil {
		rec.Error = tickErr.Error()
	}
	b.mu.Lock()
	b.ticks++
	b.lastTickAt = now
	b.tickLog = append(b.tickLog, rec)
	if len(b.tickLog) > maxTickLog {
		b.tickLog = b.tickLog[len(b.tickLog)-maxTickLog:]
	}
	b.mu.Unlock()
}

// TickLog returns up to limit most recent tick debug records (oldest first).
func (b *Bot) TickLog(limit int) []TickRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.tickLog)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]TickRecord, 0, limit)
	if n == 0 {
		return out
	}
	start := n - limit
	for _, r := range b.tickLog[start:] {
		cp := r
		if r.Telemetry != nil {
			cp.Telemetry = make(map[string]any, len(r.Telemetry))
			for k, v := range r.Telemetry {
				cp.Telemetry[k] = v
			}
		}
		out = append(out, cp)
	}
	return out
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
	s := Status{ID: b.ID, Running: b.running, Ticks: b.ticks, StartedAt: b.startedAt, LastTickAt: b.lastTickAt, LastErrorAt: b.lastErrAt}
	if b.lastErr != nil {
		s.LastError = b.lastErr.Error()
	}
	return s
}

func (b *Bot) setError(err error) {
	b.mu.Lock()
	b.lastErr = err
	if err != nil {
		b.lastErrAt = time.Now().UTC()
	}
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

// Reconfigure applies params to the live strategy if it supports hot updates.
func (b *Bot) Reconfigure(ctx context.Context, params map[string]any) error {
	b.mu.Lock()
	s := b.strategy
	b.mu.Unlock()
	rc, ok := s.(strategy.Reconfigurable)
	if !ok {
		return errors.New("strategy does not support hot reconfiguration")
	}
	return rc.Reconfigure(ctx, params)
}

// Telemetry returns a merged map of strategy-specific telemetry (price and
// timestamps are added by the API layer).
func (b *Bot) Telemetry() map[string]any {
	b.mu.Lock()
	s := b.strategy
	price := b.price
	ticks := b.ticks
	lastTick := b.lastTickAt
	started := b.startedAt
	b.mu.Unlock()
	out := map[string]any{
		"price": price, "ticks": ticks,
		"lastTickAt": lastTick, "startedAt": started,
	}
	if tp, ok := s.(strategy.TelemetryProvider); ok {
		for k, v := range tp.Telemetry() {
			out[k] = v
		}
	}
	return out
}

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
