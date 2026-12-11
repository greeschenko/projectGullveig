package manager

import (
	"context"
	"fmt"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

// BrokerFactory creates a broker for a symbol (exchange-backed in production).
type BrokerFactory func(symbol string) strategy.Broker

// MarketFactory creates a market-snapshot provider for a symbol.
type MarketFactory func(symbol string) core.MarketFunc

// StrategyFactory builds a strategy instance by name, given its broker.
type StrategyFactory func(name string, broker strategy.Broker) (strategy.Strategy, error)

// StartRequest describes a request to start a bot.
type StartRequest struct {
	Symbol      string
	Strategy    string
	Params      map[string]any
	BudgetQuote float64
	BudgetBase  float64
	Interval    time.Duration
	StartPrice  float64
}

// Record is a snapshot of a running bot.
type Record struct {
	ID          string
	Symbol      string
	Strategy    string
	BudgetQuote float64
	BudgetBase  float64
	CreatedAt   time.Time
	Bot         *core.Bot
	Ledger      *wallet.Ledger
	Broker      strategy.Broker
}

// Manager owns all bots and enforces the total budget across them.
type Manager struct {
	mu sync.Mutex

	totalQuote    float64
	totalBase     float64
	reservedQuote float64
	reservedBase  float64

	brokerFactory   BrokerFactory
	marketFactory   MarketFactory
	strategyFactory StrategyFactory

	bots map[string]*Record
	seq  int

	rootCtx context.Context
}

func New(totalQuote, totalBase float64, bf BrokerFactory, mf MarketFactory, sf StrategyFactory) *Manager {
	return &Manager{
		totalQuote:      totalQuote,
		totalBase:       totalBase,
		brokerFactory:   bf,
		marketFactory:   mf,
		strategyFactory: sf,
		bots:            make(map[string]*Record),
		rootCtx:         context.Background(),
	}
}

// SetRootContext sets the lifetime context for bots started via the manager.
// Bots are bound to this context, not to the (per-request) Start context.
func (m *Manager) SetRootContext(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rootCtx = ctx
}

// Start creates and starts a bot if the requested budget fits.
func (m *Manager) Start(ctx context.Context, req StartRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if req.BudgetQuote > m.totalQuote-m.reservedQuote {
		return "", fmt.Errorf("insufficient quote budget: requested %v, available %v", req.BudgetQuote, m.totalQuote-m.reservedQuote)
	}
	if req.BudgetBase > m.totalBase-m.reservedBase {
		return "", fmt.Errorf("insufficient base budget: requested %v, available %v", req.BudgetBase, m.totalBase-m.reservedBase)
	}

	broker := m.brokerFactory(req.Symbol)
	strat, err := m.strategyFactory(req.Strategy, broker)
	if err != nil {
		return "", err
	}

	m.seq++
	id := fmt.Sprintf("bot-%d", m.seq)
	ledger := wallet.New(req.BudgetQuote, req.BudgetBase, req.StartPrice)
	market := m.marketFactory(req.Symbol)
	bot := core.New(id, strat, ledger, req.Interval, market)

	initial := strategy.Market{Symbol: req.Symbol, Price: req.StartPrice}
	if err := bot.Start(m.rootCtx, initial, req.Params); err != nil {
		return "", err
	}

	m.bots[id] = &Record{
		ID:          id,
		Symbol:      req.Symbol,
		Strategy:    req.Strategy,
		BudgetQuote: req.BudgetQuote,
		BudgetBase:  req.BudgetBase,
		CreatedAt:   time.Now(),
		Bot:         bot,
		Ledger:      ledger,
		Broker:      broker,
	}
	m.reservedQuote += req.BudgetQuote
	m.reservedBase += req.BudgetBase
	return id, nil
}

// Stop stops a bot and releases its reserved budget.
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.mu.Lock()
	rec, ok := m.bots[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown bot %s", id)
	}
	delete(m.bots, id)
	m.reservedQuote -= rec.BudgetQuote
	m.reservedBase -= rec.BudgetBase
	m.mu.Unlock()

	return rec.Bot.Stop(ctx)
}

// StopAll stops every bot.
func (m *Manager) StopAll(ctx context.Context) error {
	m.mu.Lock()
	ids := make([]string, 0, len(m.bots))
	for id := range m.bots {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	var firstErr error
	for _, id := range ids {
		if err := m.Stop(ctx, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) Get(id string) (Record, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.bots[id]
	if !ok {
		return Record{}, false
	}
	return *rec, true
}

func (m *Manager) List() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Record, 0, len(m.bots))
	for _, rec := range m.bots {
		out = append(out, *rec)
	}
	return out
}

func (m *Manager) ReservedQuote() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reservedQuote
}

func (m *Manager) ReservedBase() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reservedBase
}

func (m *Manager) AvailableQuote() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalQuote - m.reservedQuote
}

func (m *Manager) AvailableBase() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalBase - m.reservedBase
}

// RunSync periodically polls each bot's broker for fills/cancellations and
// routes them to the bot's strategy. It blocks until ctx is done.
func (m *Manager) RunSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.syncOnce(ctx)
		}
	}
}

// SyncOnce performs a single fill/cancel routing pass over all bots.
func (m *Manager) SyncOnce(ctx context.Context) { m.syncOnce(ctx) }

// syncOnce performs a single fill/cancel routing pass over all bots.
func (m *Manager) syncOnce(ctx context.Context) {
	for _, rec := range m.List() {
		fs, ok := rec.Broker.(strategy.FillSource)
		if !ok {
			continue
		}
		events, err := fs.PollEvents(ctx)
		if err != nil {
			continue
		}
		for _, ev := range events {
			switch ev.Status {
			case exchange.OrderStatusFilled:
				_ = rec.Bot.OnFill(ctx, strategy.Fill{
					OrderID: ev.OrderID,
					Symbol:  rec.Symbol,
					Side:    ev.Side,
					Price:   ev.Price,
					Qty:     ev.Qty,
					Fee:     ev.Fee,
				})
			case exchange.OrderStatusCanceled, exchange.OrderStatusExpired, exchange.OrderStatusRejected:
				rec.Bot.OnCancel(ctx, ev.OrderID)
			}
		}
	}
}
