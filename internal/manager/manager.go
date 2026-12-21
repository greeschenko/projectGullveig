package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/utils"
	"greeschenko/projectGullveig/internal/wallet"
)

// Persistence is an optional sink for bot state and trades.
type Persistence interface {
	SaveBot(id, symbol, strategyName, paramsJSON, status, mode string, budgetQuote, budgetBase float64, createdAt time.Time) error
	DeleteBot(id string) error
	SaveTrade(botID, symbol, side string, price, qty, fee float64, orderID string, ts time.Time) error
	SaveEquity(botID string, ts time.Time, netWorth, realized, unrealized, drawdown float64) error
	Audit(actor, action, detail string, ts time.Time) error
}

// RiskLimits are global guardrails enforced when starting bots. A zero value
// for any field disables that particular limit.
type RiskLimits struct {
	MaxBots              int     `json:"maxBots"`
	MaxPerBotBudget      float64 `json:"maxPerBotBudget"`
	MaxTotalBudgetPct    float64 `json:"maxTotalBudgetPct"`
	MaxPairExposure      float64 `json:"maxPairExposure"`
	GlobalMaxDrawdownPct float64 `json:"globalMaxDrawdownPct"`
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
	BaseAsset   string
	Strategy    string
	ParamsJSON  string
	BudgetQuote float64
	BudgetBase  float64
	CreatedAt   time.Time
	Bot         *core.Bot
	Ledger      *wallet.Ledger
	Broker      strategy.Broker
}

// AssetBalance reports total/reserved/available base-asset budget for one coin.
type AssetBalance struct {
	Asset     string  `json:"asset"`
	Total     float64 `json:"total"`
	Reserved  float64 `json:"reserved"`
	Available float64 `json:"available"`
}

// Manager owns all bots and enforces the total budget across them.
type Manager struct {
	mu sync.Mutex

	totalQuote    float64
	reservedQuote float64
	totalBases    map[string]float64
	reservedBases map[string]float64
	// legacyBase is true for New(totalQuote, totalBase, ...): one unnamed base
	// asset shared by all bots (backwards compatible with single-pair callers).
	legacyBase      bool
	legacyBaseAsset string

	brokerFactory   BrokerFactory
	marketFactory   MarketFactory
	strategyFactory StrategyFactory

	bots map[string]*Record
	seq  int

	rootCtx   context.Context
	persist   Persistence
	eventSink func(eventType string, data map[string]any)
	alertSink func(severity, alertType, message string)
	mode      string
	limits    RiskLimits
	halted    bool

	// stopping marks bots whose Stop is in flight (kept in bots/ledger until
	// the final atomic removal so expected balances stay continuous).
	stopping map[string]bool

	peakNetWorth float64
}

func New(totalQuote, totalBase float64, bf BrokerFactory, mf MarketFactory, sf StrategyFactory) *Manager {
	m := NewWithBaseAssets(totalQuote, map[string]float64{"": totalBase}, bf, mf, sf)
	m.legacyBase = true
	return m
}

// NewWithBaseAssets constructs a manager with independent base-asset budgets
// keyed by asset symbol (e.g. {"ETH": 1.5, "BTC": 0.2}). Each bot's symbol
// determines which base asset its budget is reserved from.
func NewWithBaseAssets(totalQuote float64, bases map[string]float64, bf BrokerFactory, mf MarketFactory, sf StrategyFactory) *Manager {
	tb := make(map[string]float64, len(bases))
	for k, v := range bases {
		tb[strings.ToUpper(k)] = v
	}
	return &Manager{
		totalQuote:      totalQuote,
		totalBases:      tb,
		reservedBases:   make(map[string]float64),
		brokerFactory:   bf,
		marketFactory:   mf,
		strategyFactory: sf,
		bots:            make(map[string]*Record),
		stopping:        make(map[string]bool),
		rootCtx:         context.Background(),
	}
}

// baseKeyLocked maps an asset name to the internal balance-map key.
func (m *Manager) baseKeyLocked(asset string) string {
	if m.legacyBase {
		return ""
	}
	return strings.ToUpper(asset)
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

// SetEventSink attaches an optional publisher for bot protection events.
func (m *Manager) SetEventSink(fn func(eventType string, data map[string]any)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.eventSink = fn
}

// SetAlertSink attaches an optional alert callback (wired to the tracker in
// the daemon so protection events also reach alerts/notifications).
func (m *Manager) SetAlertSink(fn func(severity, alertType, message string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alertSink = fn
}

// SetLimits configures global guardrails enforced on Start.
func (m *Manager) SetLimits(l RiskLimits) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limits = l
}

// Limits returns the current global risk limits.
func (m *Manager) Limits() RiskLimits {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limits
}

// Portfolio aggregates per-bot ledger snapshots at each bot's last price.
type Portfolio struct {
	Bots          int     `json:"bots"`
	TotalNetWorth float64 `json:"totalNetWorth"`
	InitialWorth  float64 `json:"initialWorth"`
	TotalPnL      float64 `json:"totalPnL"`
	ReturnPct     float64 `json:"returnPct"`
	Realized      float64 `json:"realized"`
	Unrealized    float64 `json:"unrealized"`
	Fees          float64 `json:"fees"`
}

func (m *Manager) Portfolio() Portfolio {
	var p Portfolio
	for _, rec := range m.List() {
		s := rec.Ledger.Snapshot(rec.Bot.MarketPrice())
		p.Bots++
		p.TotalNetWorth += s.NetWorth
		p.InitialWorth += rec.Ledger.InitialWorth()
		p.Realized += s.Realized
		p.Unrealized += s.Unrealized
		p.Fees += s.Fees
	}
	p.TotalPnL = p.TotalNetWorth - p.InitialWorth
	if p.InitialWorth > 0 {
		p.ReturnPct = p.TotalPnL / p.InitialWorth * 100
	}
	return p
}

// ExpectedBalances returns the quote and summed base balances implied by the
// virtual budgets and bot ledgers (compatibility helper for single-base use;
// prefer ExpectedAssetBalances for multi-asset reconciliation).
func (m *Manager) ExpectedBalances() (quote, base float64) {
	quote, bases := m.ExpectedAssetBalances()
	for _, v := range bases {
		base += v
	}
	return quote, base
}

// ExpectedAssetBalances returns the expected quote balance and per-base-asset
// balances (including funds held by running bot ledgers).
func (m *Manager) ExpectedAssetBalances() (quote float64, bases map[string]float64) {
	m.mu.Lock()
	quote = m.totalQuote - m.reservedQuote
	bases = make(map[string]float64, len(m.totalBases))
	for k, v := range m.totalBases {
		bases[k] = v - m.reservedBases[k]
	}
	recs := make([]Record, 0, len(m.bots))
	for _, r := range m.bots {
		recs = append(recs, *r)
	}
	legacyLabel := m.legacyBaseAsset
	legacy := m.legacyBase
	m.mu.Unlock()

	for _, rec := range recs {
		quote += rec.Ledger.QuoteFree() + rec.Ledger.QuoteLocked()
		key := rec.BaseAsset
		if legacy {
			key = ""
		}
		bases[key] += rec.Ledger.BaseFree() + rec.Ledger.BaseLocked()
	}
	if legacy && legacyLabel != "" {
		if v, ok := bases[""]; ok {
			delete(bases, "")
			bases[legacyLabel] = v
		}
	}
	return quote, bases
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
	if m.limits.MaxPairExposure > 0 {
		var symReserved float64
		for _, r := range m.bots {
			if r.Symbol == req.Symbol {
				symReserved += r.BudgetQuote
			}
		}
		if symReserved+req.BudgetQuote > m.limits.MaxPairExposure {
			return "", fmt.Errorf("pair exposure %v would exceed limit %v for %s", symReserved+req.BudgetQuote, m.limits.MaxPairExposure, req.Symbol)
		}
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
	baseAsset, _ := utils.ParsePair(req.Symbol)
	if m.legacyBase && m.legacyBaseAsset == "" && baseAsset != "" {
		m.legacyBaseAsset = baseAsset
	}
	bkey := m.baseKeyLocked(baseAsset)
	availBase := m.totalBases[bkey] - m.reservedBases[bkey]
	if req.BudgetBase > availBase {
		if m.legacyBase {
			return "", fmt.Errorf("insufficient base budget: requested %v, available %v", req.BudgetBase, availBase)
		}
		return "", fmt.Errorf("insufficient base budget %s: requested %v, available %v", baseAsset, req.BudgetBase, availBase)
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

	paramsJSON, _ := json.Marshal(req.Params)
	m.bots[id] = &Record{
		ID:          id,
		Symbol:      req.Symbol,
		BaseAsset:   baseAsset,
		Strategy:    req.Strategy,
		ParamsJSON:  string(paramsJSON),
		BudgetQuote: req.BudgetQuote,
		BudgetBase:  req.BudgetBase,
		CreatedAt:   time.Now(),
		Bot:         bot,
		Ledger:      ledger,
		Broker:      broker,
	}
	m.reservedQuote += req.BudgetQuote
	m.reservedBases[bkey] += req.BudgetBase

	if m.persist != nil {
		rec := m.bots[id]
		_ = m.persist.SaveBot(rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "running", m.mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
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
	if m.stopping[id] {
		m.mu.Unlock()
		return fmt.Errorf("bot %s is already stopping", id)
	}
	m.stopping[id] = true
	persist := m.persist
	mode := m.mode
	m.mu.Unlock()

	// Stop the bot (cancelling its open orders) while its ledger still counts
	// toward expected balances, so reconciliation stays continuous.
	err := rec.Bot.Stop(ctx)

	// Atomically remove the bot, absorb whatever its ledger still holds
	// (quote/base, including positions and PnL from fills), and release its
	// reserved budget so totals keep matching the real account.
	lq := rec.Ledger.QuoteFree() + rec.Ledger.QuoteLocked()
	lb := rec.Ledger.BaseFree() + rec.Ledger.BaseLocked()
	m.mu.Lock()
	delete(m.bots, id)
	delete(m.stopping, id)
	bkey := m.baseKeyLocked(rec.BaseAsset)
	m.totalQuote += lq - rec.BudgetQuote
	m.totalBases[bkey] += lb - rec.BudgetBase
	m.reservedQuote -= rec.BudgetQuote
	m.reservedBases[bkey] -= rec.BudgetBase
	m.mu.Unlock()

	if persist != nil {
		// Archive the bot as stopped (keep metadata for bot detail/history).
		_ = persist.SaveBot(rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "stopped", mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		_ = persist.Audit("system", "bot.stopped", id, time.Now())
	}

	return err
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

// Recenter asks a running grid-like bot to cancel its orders and place a
// fresh grid at the current market price (clears pause, resets shift budget).
func (m *Manager) Recenter(ctx context.Context, id string) error {
	rec, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("unknown bot %s", id)
	}
	price := rec.Bot.MarketPrice()
	if price <= 0 {
		return fmt.Errorf("bot %s has no market price yet", id)
	}
	if err := rec.Bot.Recenter(ctx, price); err != nil {
		return err
	}
	m.drainProtectionEvents(rec)
	return nil
}

// Update stops and restarts a bot with new params (same id/symbol/strategy/budget).
func (m *Manager) Update(ctx context.Context, id string, params map[string]any, startPrice float64, interval time.Duration) error {
	m.mu.Lock()
	rec, ok := m.bots[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown bot %s", id)
	}
	req := StartRequest{
		ID:          id,
		Symbol:      rec.Symbol,
		Strategy:    rec.Strategy,
		Params:      params,
		BudgetQuote: rec.BudgetQuote,
		BudgetBase:  rec.BudgetBase,
		Interval:    interval,
		StartPrice:  startPrice,
	}
	m.mu.Unlock()

	if err := m.Stop(ctx, id); err != nil {
		return err
	}
	_, err := m.Start(ctx, req)
	return err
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
	var sum float64
	for _, v := range m.reservedBases {
		sum += v
	}
	return sum
}

func (m *Manager) ReservedBases() map[string]float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]float64, len(m.reservedBases))
	for k, v := range m.reservedBases {
		label := k
		if m.legacyBase && label == "" {
			label = m.legacyBaseAsset
		}
		if label != "" {
			out[label] = v
		}
	}
	return out
}

func (m *Manager) AvailableQuote() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totalQuote - m.reservedQuote
}

func (m *Manager) AvailableBase() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var sum float64
	for k, v := range m.totalBases {
		sum += v - m.reservedBases[k]
	}
	return sum
}

// AvailableBaseAsset returns the free base budget for a single asset.
func (m *Manager) AvailableBaseAsset(asset string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := m.baseKeyLocked(asset)
	return m.totalBases[key] - m.reservedBases[key]
}

// BaseBalances returns total/reserved/available base budgets keyed by asset.
func (m *Manager) BaseBalances() []AssetBalance {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AssetBalance, 0, len(m.totalBases))
	for k, total := range m.totalBases {
		label := k
		if m.legacyBase {
			label = m.legacyBaseAsset
			if label == "" {
				label = "BASE"
			}
		}
		res := m.reservedBases[k]
		out = append(out, AssetBalance{Asset: label, Total: total, Reserved: res, Available: total - res})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Asset < out[j].Asset })
	return out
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

// syncOnce performs a single fill/cancel routing pass over all bots, records
// equity snapshots, and enforces the global drawdown breaker.
func (m *Manager) syncOnce(ctx context.Context) {
	recs := m.List()
	var totalNetWorth float64

	for _, rec := range recs {
		m.drainProtectionEvents(rec)
		if fs, ok := rec.Broker.(strategy.FillSource); ok {
			if events, err := fs.PollEvents(ctx); err == nil {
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

		price := rec.Bot.MarketPrice()
		if price <= 0 {
			continue // no market price yet -> skip bogus net-worth snapshot
		}
		snap := rec.Ledger.Snapshot(price)
		totalNetWorth += snap.NetWorth
		if p := m.persistSink(); p != nil {
			_ = p.SaveEquity(rec.ID, time.Now(), snap.NetWorth, snap.Realized, snap.Unrealized, 0)
		}
	}

	if len(recs) == 0 {
		return
	}

	m.mu.Lock()
	limits := m.limits
	if totalNetWorth > m.peakNetWorth {
		m.peakNetWorth = totalNetWorth
	}
	peak := m.peakNetWorth
	halted := m.halted
	m.mu.Unlock()

	if limits.GlobalMaxDrawdownPct > 0 && peak > 0 && !halted {
		ddPct := (peak - totalNetWorth) / peak * 100
		if ddPct > limits.GlobalMaxDrawdownPct {
			m.Halt()
			if p := m.persistSink(); p != nil {
				_ = p.Audit("system", "risk.auto_stop", fmt.Sprintf("%.2f%%", ddPct), time.Now())
			}
			_ = m.StopAll(ctx)
		}
	}
}

// drainProtectionEvents publishes/audits grid protection actions reported by a
// bot strategy since the last sync pass.
func (m *Manager) drainProtectionEvents(rec Record) {
	evs := rec.Bot.DrainEvents()
	if len(evs) == 0 {
		return
	}
	m.mu.Lock()
	p := m.persist
	sink := m.eventSink
	alertSink := m.alertSink
	m.mu.Unlock()
	for _, ev := range evs {
		ts := ev.Time
		if ts.IsZero() {
			ts = time.Now()
		}
		detail := rec.ID + " " + ev.Detail()
		if p != nil {
			_ = p.Audit("system", ev.Type, detail, ts)
		}
		if sink != nil {
			data := ev.Data()
			data["bot"] = rec.ID
			data["symbol"] = rec.Symbol
			sink(ev.Type, data)
		}
		if alertSink != nil {
			sev := "info"
			if ev.Type == "grid.paused" {
				sev = "critical"
			} else if ev.Type == "guard.paused" || ev.Type == "grid.shifted" || ev.Type == "guard.resumed" {
				sev = "warning"
			}
			alertSink(sev, ev.Type, rec.ID+" "+rec.Symbol+" "+ev.Detail())
		}
	}
}

// RiskStatus is a point-in-time observability snapshot of budgets and limits.
type RiskStatus struct {
	Mode           string         `json:"mode,omitempty"`
	Halted         bool           `json:"halted"`
	Bots           int            `json:"bots"`
	TotalQuote     float64        `json:"totalQuote"`
	TotalBase      float64        `json:"totalBase"`
	ReservedQuote  float64        `json:"reservedQuote"`
	ReservedBase   float64        `json:"reservedBase"`
	AvailableQuote float64        `json:"availableQuote"`
	AvailableBase  float64        `json:"availableBase"`
	BaseBalances   []AssetBalance `json:"baseBalances,omitempty"`
	Portfolio      Portfolio      `json:"portfolio"`
	Limits         RiskLimits     `json:"limits"`
	PeakNetWorth   float64        `json:"peakNetWorth"`
	DrawdownPct    float64        `json:"drawdownPct"`
	TotalBudgetPct float64        `json:"totalBudgetPct"`
}

// Status returns the manager's current budget, risk and portfolio snapshot.
func (m *Manager) Status() RiskStatus {
	recs := m.List()
	port := m.Portfolio()
	m.mu.Lock()
	if port.TotalNetWorth > m.peakNetWorth {
		m.peakNetWorth = port.TotalNetWorth
	}
	var totalBase, reservedBase, availableBase float64
	balances := make([]AssetBalance, 0, len(m.totalBases))
	for k, total := range m.totalBases {
		res := m.reservedBases[k]
		label := k
		if m.legacyBase {
			label = m.legacyBaseAsset
			if label == "" {
				label = "BASE"
			}
		}
		totalBase += total
		reservedBase += res
		availableBase += total - res
		balances = append(balances, AssetBalance{Asset: label, Total: total, Reserved: res, Available: total - res})
	}
	sort.Slice(balances, func(i, j int) bool { return balances[i].Asset < balances[j].Asset })
	st := RiskStatus{
		Mode: m.mode, Halted: m.halted, Bots: len(recs),
		TotalQuote: m.totalQuote, TotalBase: totalBase,
		ReservedQuote: m.reservedQuote, ReservedBase: reservedBase,
		AvailableQuote: m.totalQuote - m.reservedQuote,
		AvailableBase:  availableBase, BaseBalances: balances,
		Portfolio: port, Limits: m.limits, PeakNetWorth: m.peakNetWorth,
	}
	m.mu.Unlock()
	if st.TotalQuote > 0 {
		st.TotalBudgetPct = st.ReservedQuote / st.TotalQuote * 100
	}
	if port.TotalNetWorth > 0 && st.PeakNetWorth > 0 {
		st.DrawdownPct = (st.PeakNetWorth - port.TotalNetWorth) / st.PeakNetWorth * 100
		if st.DrawdownPct < 0 {
			st.DrawdownPct = 0
		}
	}
	return st
}
