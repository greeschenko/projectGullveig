package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

// Persistence is an optional sink for bot state and trades.
type Persistence interface {
	SaveBot(id, symbol, strategyName, paramsJSON, status, mode string, budgetQuote, budgetBase float64, createdAt time.Time) error
	DeleteBot(id string) error
	SaveTrade(botID, symbol, side string, price, qty, fee float64, orderID string, ts time.Time) error
	Audit(actor, action, detail string, ts time.Time) error
}

// RiskLimits are global guardrails enforced when starting bots. A zero value
// for any field disables that particular limit.
type RiskLimits struct {
	MaxBots           int     // max concurrent bots
	MaxPerBotBudget   float64 // max quote budget per bot
	MaxTotalBudgetPct float64 // max fraction (0..1) of total quote that may be reserved
}

// BrokerFactory creates a broker for a symbol (exchange-backed in production).
type BrokerFactory func(symbol string) strategy.Broker

// MarketFactory creates a market-snapshot provider for a symbol.
type MarketFactory func(symbol string) core.MarketFunc

// StrategyFactory builds a strategy instance by name, given its broker.
type StrategyFactory func(name string, broker strategy.Broker) (strategy.Strategy, error)

// StartRequest describes a request to start a bot.
type StartRequest struct {
	ID          string // optional; if set, used as-is (for restore)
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
	persist Persistence
	mode    string
	limits  RiskLimits
	halted  bool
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

// SetPersistence attaches an optional persistence sink.
func (m *Manager) SetPersistence(p Persistence) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.persist = p
}

// SetMode records the trading mode (used when persisting bots).
func (m *Manager) SetMode(mode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mode = mode
}

// SetLimits configures global guardrails enforced on Start.
func (m *Manager) SetLimits(l RiskLimits) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limits = l
}

// Halt engages the kill switch: no new bots can start until Resume is called.
func (m *Manager) Halt() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.halted = true
	if m.persist != nil {
		_ = m.persist.Audit("system", "risk.halt", "", time.Now())
	}
}

// Resume disengages the kill switch.
func (m *Manager) Resume() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.halted = false
	if m.persist != nil {
		_ = m.persist.Audit("system", "risk.resume", "", time.Now())
	}
}

func (m *Manager) Halted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.halted
}

// EmergencyStop halts trading and stops all bots (kill switch).
func (m *Manager) EmergencyStop(ctx context.Context) error {
	m.Halt()
	return m.StopAll(ctx)
}

// Start creates and starts a bot if the requested budget fits.
func (m *Manager) Start(ctx context.Context, req StartRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.halted {
		return "", fmt.Errorf("trading halted (kill switch engaged)")
	}
	if m.limits.MaxBots > 0 && len(m.bots) >= m.limits.MaxBots {
		return "", fmt.Errorf("max bots reached: %d", m.limits.MaxBots)
	}
	if m.limits.MaxPerBotBudget > 0 && req.BudgetQuote > m.limits.MaxPerBotBudget {
		return "", fmt.Errorf("per-bot budget %v exceeds limit %v", req.BudgetQuote, m.limits.MaxPerBotBudget)
	}
	if m.limits.MaxTotalBudgetPct > 0 && m.totalQuote > 0 {
		cap := m.totalQuote * m.limits.MaxTotalBudgetPct
		if m.reservedQuote+req.BudgetQuote > cap {
			return "", fmt.Errorf("total reserved budget would exceed %.0f%% of quote (cap %v)", m.limits.MaxTotalBudgetPct*100, cap)
		}
	}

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

	var id string
	if req.ID != "" {
		id = req.ID
		m.bumpSeq(id)
	} else {
		m.seq++
		id = fmt.Sprintf("bot-%d", m.seq)
	}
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

	if m.persist != nil {
		paramsJSON, _ := json.Marshal(req.Params)
		rec := m.bots[id]
		_ = m.persist.SaveBot(rec.ID, rec.Symbol, rec.Strategy, string(paramsJSON), "running", m.mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		_ = m.persist.Audit("system", "bot.started", id, time.Now())
	}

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
	persist := m.persist
	m.mu.Unlock()

	if persist != nil {
		_ = persist.DeleteBot(id)
		_ = persist.Audit("system", "bot.stopped", id, time.Now())
	}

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

func (m *Manager) persistSink() Persistence {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.persist
}

// bumpSeq keeps new auto-generated ids above any restored id. Caller holds mu.
func (m *Manager) bumpSeq(id string) {
	const prefix = "bot-"
	if !strings.HasPrefix(id, prefix) {
		return
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); err == nil && n > m.seq {
		m.seq = n
	}
}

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
				if p := m.persistSink(); p != nil {
					_ = p.SaveTrade(rec.ID, rec.Symbol, string(ev.Side), ev.Price, ev.Qty, ev.Fee, ev.OrderID, time.Now())
				}
			case exchange.OrderStatusCanceled, exchange.OrderStatusExpired, exchange.OrderStatusRejected:
				rec.Bot.OnCancel(ctx, ev.OrderID)
			}
		}
	}
}
