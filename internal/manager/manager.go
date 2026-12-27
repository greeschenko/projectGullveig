package manager

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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

// RunPersistence is an optional richer persistence capability that keeps
// immutable run ids and full PnL/equity fields. Adapters should implement it;
// the older Persistence methods remain as fallback for tests/legacy stores.
type RunPersistence interface {
	SaveBotRun(runID, id, symbol, strategyName, paramsJSON, status, mode string, budgetQuote, budgetBase float64, createdAt time.Time) error
	SaveTradeRun(runID, botID, symbol, side string, price, qty, fee float64, orderID string, ts time.Time) error
	SaveEquityRun(runID, botID string, ts time.Time, netWorth, realizedGross, realizedNet, unrealized, fees, drawdown float64) error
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

// EquityAsset is one priced component of the managed global equity.
type EquityAsset struct {
	Asset  string  `json:"asset"`
	Symbol string  `json:"symbol,omitempty"`
	Amount float64 `json:"amount"`
	Price  float64 `json:"price"`
	Value  float64 `json:"value"`
}

// GlobalEquity values all managed capital: unallocated quote/base balances
// plus active bot ledgers, so stopping/flattening a bot does not change the
// global equity baseline. Priced is false when a non-zero base asset could not
// be valued; callers must not trigger drawdown protection from an unpriced
// snapshot.
type GlobalEquity struct {
	Quote     float64       `json:"quote"`
	BaseValue float64       `json:"baseValue"`
	Total     float64       `json:"total"`
	Priced    bool          `json:"priced"`
	Unpriced  []string      `json:"unpriced,omitempty"`
	Assets    []EquityAsset `json:"assets,omitempty"`
}

type priceCacheEntry struct {
	price float64
	at    time.Time
}

// BrokerFactory creates a broker for a symbol (exchange-backed in production).
type BrokerFactory func(symbol string) strategy.Broker

// MarketFactory creates a market-snapshot provider for a symbol.
type MarketFactory func(symbol string) core.MarketFunc

// StrategyFactory builds a strategy instance by name, given its broker.
type StrategyFactory func(name string, broker strategy.Broker) (strategy.Strategy, error)

// StartRequest describes a request to start a bot.
type StartRequest struct {
	ID          string // optional; if set, used as-is (for restore/update)
	RunID       string // optional; immutable run id (new run generated when empty)
	Symbol      string
	Strategy    string
	Params      map[string]any
	BudgetQuote float64
	BudgetBase  float64
	Interval    time.Duration
	StartPrice  float64
}

// BotRiskPolicy holds optional generic per-bot risk limits.
type BotRiskPolicy struct {
	StopLossPct         float64 `json:"stopLossPct,omitempty"`
	TakeProfitPct       float64 `json:"takeProfitPct,omitempty"`
	MaxLosingRoundtrips int     `json:"maxLosingRoundtrips,omitempty"`
	MaxExposureQuote    float64 `json:"maxExposureQuote,omitempty"`
}

func parseBotRiskPolicy(params map[string]any) BotRiskPolicy {
	get := func(k string) float64 {
		if params == nil {
			return 0
		}
		v, _ := params[k].(float64)
		return v
	}
	return BotRiskPolicy{
		StopLossPct: get("riskStopLossPct"), TakeProfitPct: get("riskTakeProfitPct"),
		MaxLosingRoundtrips: int(get("maxLosingRoundtrips")), MaxExposureQuote: get("maxExposureQuote"),
	}
}

// Record is a snapshot of a running bot.
type Record struct {
	ID          string
	RunID       string
	Symbol      string
	BaseAsset   string
	Strategy    string
	ParamsJSON  string
	BudgetQuote float64
	BudgetBase  float64
	Interval    time.Duration
	RiskPolicy  BotRiskPolicy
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

// HaltInfo describes why trading is halted (kill switch / breaker / live
// handshake) so callers get an actionable reason instead of a bare flag.
type HaltInfo struct {
	Halted     bool           `json:"halted"`
	Reason     string         `json:"reason,omitempty"`
	Message    string         `json:"message,omitempty"`
	Actor      string         `json:"actor,omitempty"`
	At         time.Time      `json:"at,omitempty"`
	Values     map[string]any `json:"values,omitempty"`
	Resettable bool           `json:"resettable"`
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

	rootCtx    context.Context
	persist    Persistence
	eventSink  func(eventType string, data map[string]any)
	alertSink  func(severity, alertType, message string)
	mode       string
	limits     RiskLimits
	halted     bool
	haltInfo   HaltInfo
	symbols    map[string]bool
	symbolList []string

	// stopping marks bots whose Stop is in flight (kept in bots/ledger until
	// the final atomic removal so expected balances stay continuous).
	stopping map[string]bool
	losing   map[string]int

	peakNetWorth  float64
	peakAt        time.Time
	globalEquity  GlobalEquity
	drawdownPct   float64
	baseSymbols   map[string]string
	priceProvider func(ctx context.Context, symbol string) (float64, error)
	priceCache    map[string]priceCacheEntry
	priceTTL      time.Duration
	largeFeeUSD   float64
	equitySink    func(GlobalEquity, time.Time)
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
		losing:          make(map[string]int),
		baseSymbols:     make(map[string]string),
		priceCache:      make(map[string]priceCacheEntry),
		priceTTL:        30 * time.Second,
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

// SetSymbols configures the tradable-symbol whitelist enforced on Start.
// Passing an empty list disables whitelist validation (useful in unit tests).
func (m *Manager) SetSymbols(syms []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.symbolList = nil
	if len(syms) == 0 {
		m.symbols = nil
		return
	}
	set := make(map[string]bool, len(syms))
	if m.baseSymbols == nil {
		m.baseSymbols = make(map[string]string)
	}
	for _, s := range syms {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s == "" || set[s] {
			continue
		}
		set[s] = true
		m.symbolList = append(m.symbolList, s)
		if base, _ := utils.ParsePair(s); base != "" {
			m.baseSymbols[strings.ToUpper(base)] = s
		}
	}
	m.symbols = set
}

// SetPriceProvider configures the quote-price lookup used to value
// unallocated base balances in global equity/drawdown calculations. When unset,
// the manager falls back to marketFactory(symbol) snapshots.
func (m *Manager) SetPriceProvider(fn func(ctx context.Context, symbol string) (float64, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.priceProvider = fn
	if m.priceCache == nil {
		m.priceCache = make(map[string]priceCacheEntry)
	}
}

// SetGlobalEquitySink attaches a callback invoked after every priced or
// unpriced global equity computation (used for portfolio history snapshots).
func (m *Manager) SetGlobalEquitySink(fn func(GlobalEquity, time.Time)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.equitySink = fn
}

// Symbols returns the configured tradable symbol whitelist (may be empty).
func (m *Manager) Symbols() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.symbolList))
	copy(out, m.symbolList)
	return out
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

// UpdateLimits replaces risk limits and audits old -> new values.
func (m *Manager) UpdateLimits(actor string, l RiskLimits) {
	if actor == "" {
		actor = "system"
	}
	now := time.Now().UTC()
	m.mu.Lock()
	old := m.limits
	m.limits = l
	p := m.persist
	m.mu.Unlock()
	if p != nil {
		_ = p.Audit(actor, "risk.limits_updated", fmt.Sprintf("old=%+v new=%+v", old, l), now)
	}
}

// Portfolio aggregates per-bot ledger snapshots at each bot's last price.
type Portfolio struct {
	Bots          int     `json:"bots"`
	TotalNetWorth float64 `json:"totalNetWorth"`
	InitialWorth  float64 `json:"initialWorth"`
	TotalPnL      float64 `json:"totalPnL"`
	ReturnPct     float64 `json:"returnPct"`
	Realized      float64 `json:"realized"` // gross realized PnL (compat)
	RealizedGross float64 `json:"realizedGross"`
	RealizedNet   float64 `json:"realizedNet"`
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
	p.RealizedGross = p.Realized
	p.RealizedNet = p.RealizedGross - p.Fees
	p.TotalPnL = p.TotalNetWorth - p.InitialWorth
	if p.InitialWorth > 0 {
		p.ReturnPct = p.TotalPnL / p.InitialWorth * 100
	}
	return p
}

// computeGlobalEquity values all managed capital (unallocated quote/base plus
// active bot ledgers) at current market prices. Stopping/flattening a bot moves
// funds back into unallocated totals, so global equity stays continuous and the
// drawdown breaker no longer triggers false halts after portfolio resizing.
func (m *Manager) computeGlobalEquity(ctx context.Context) (GlobalEquity, bool) {
	now := time.Now().UTC()
	m.mu.Lock()
	quoteAvail := m.totalQuote - m.reservedQuote
	bases := make(map[string]float64, len(m.totalBases))
	for k, total := range m.totalBases {
		bases[k] = total - m.reservedBases[k]
	}
	recs := make([]Record, 0, len(m.bots))
	for _, r := range m.bots {
		recs = append(recs, *r)
	}
	baseSymbols := make(map[string]string, len(m.baseSymbols))
	for k, v := range m.baseSymbols {
		baseSymbols[k] = v
	}
	symbolList := append([]string(nil), m.symbolList...)
	legacy := m.legacyBase
	legacyLabel := m.legacyBaseAsset
	provider := m.priceProvider
	mf := m.marketFactory
	cache := make(map[string]priceCacheEntry, len(m.priceCache))
	for k, v := range m.priceCache {
		cache[k] = v
	}
	ttl := m.priceTTL
	m.mu.Unlock()
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	quote := quoteAvail
	byAsset := make(map[string]float64)
	for k, v := range bases {
		label := strings.ToUpper(k)
		if legacy && k == "" {
			label = strings.ToUpper(legacyLabel)
		}
		if label == "" {
			label = "BASE"
		}
		byAsset[label] += v
	}
	activePrices := map[string]float64{}
	for _, rec := range recs {
		quote += rec.Ledger.QuoteFree() + rec.Ledger.QuoteLocked()
		label := strings.ToUpper(rec.BaseAsset)
		if label == "" {
			_, base := utils.ParsePair(rec.Symbol)
			label = strings.ToUpper(base)
		}
		if label != "" && label != "BASE" {
			byAsset[label] += rec.Ledger.BaseFree() + rec.Ledger.BaseLocked()
		}
		if rec.Symbol != "" {
			if _, ok := baseSymbols[label]; !ok {
				baseSymbols[label] = rec.Symbol
			}
			if p := rec.Bot.MarketPrice(); p > 0 {
				activePrices[rec.Symbol] = p
			}
		}
	}
	// Legacy single-base managers may not have a base label before any bot has
	// started; if there is exactly one configured symbol, use it for pricing.
	if legacy && len(recs) == 0 && len(symbolList) == 1 {
		_, base := utils.ParsePair(symbolList[0])
		if base != "" {
			if amt, ok := byAsset["BASE"]; ok {
				delete(byAsset, "BASE")
				byAsset[strings.ToUpper(base)] += amt
				if _, exists := baseSymbols[strings.ToUpper(base)]; !exists {
					baseSymbols[strings.ToUpper(base)] = symbolList[0]
				}
			}
		}
	}

	labels := make([]string, 0, len(byAsset))
	for k := range byAsset {
		labels = append(labels, k)
	}
	sort.Strings(labels)
	eq := GlobalEquity{Quote: quote, Priced: true}
	updates := map[string]priceCacheEntry{}
	for _, label := range labels {
		amount := byAsset[label]
		if math.Abs(amount) <= 1e-12 {
			continue
		}
		symbol := baseSymbols[label]
		price := activePrices[symbol]
		if price <= 0 && symbol != "" {
			if e, ok := cache[symbol]; ok && e.price > 0 && now.Sub(e.at) <= ttl {
				price = e.price
			}
		}
		if price <= 0 && symbol != "" {
			if provider != nil {
				if v, err := provider(ctx, symbol); err == nil && v > 0 {
					price = v
				}
			}
			if price <= 0 && mf != nil {
				if snap, err := mf(symbol)(ctx); err == nil && snap.Price > 0 {
					price = snap.Price
				}
			}
			if price > 0 {
				updates[symbol] = priceCacheEntry{price: price, at: now}
			}
		}
		if price <= 0 {
			eq.Priced = false
			eq.Unpriced = append(eq.Unpriced, label)
			continue
		}
		value := amount * price
		eq.BaseValue += value
		eq.Assets = append(eq.Assets, EquityAsset{Asset: label, Symbol: symbol, Amount: amount, Price: price, Value: value})
	}
	eq.Total = eq.Quote + eq.BaseValue
	if len(updates) > 0 {
		m.mu.Lock()
		if m.priceCache == nil {
			m.priceCache = map[string]priceCacheEntry{}
		}
		for k, v := range updates {
			m.priceCache[k] = v
		}
		m.mu.Unlock()
	}
	return eq, eq.Priced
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

// SetLargeFeeThreshold configures a per-fill fee that triggers a large_fee alert.
func (m *Manager) SetLargeFeeThreshold(usd float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.largeFeeUSD = usd
}

// Halt engages the kill switch without extra details (compatibility helper).
func (m *Manager) Halt() {
	m.HaltWithReason("manual", "trading halted by operator", "system", nil)
}

// HaltWithReason engages the kill switch and records why/when/who so status
// and start errors can explain the halt.
func (m *Manager) HaltWithReason(reason, message, actor string, values map[string]any) {
	now := time.Now().UTC()
	m.mu.Lock()
	m.halted = true
	m.haltInfo = HaltInfo{
		Halted: true, Reason: reason, Message: message, Actor: actor,
		At: now, Values: values, Resettable: true,
	}
	p := m.persist
	m.mu.Unlock()
	if p != nil {
		detail := reason
		if message != "" {
			detail += ": " + message
		}
		_ = p.Audit(actor, "risk.halt", detail, now)
	}
}

// Resume disengages the kill switch (compatibility helper).
func (m *Manager) Resume() { m.ResumeWithReason("system", "") }

// ResumeWithReason disengages the kill switch and audits who/why.
func (m *Manager) ResumeWithReason(actor, reason string) {
	now := time.Now().UTC()
	m.mu.Lock()
	wasHalted := m.halted
	prev := m.haltInfo
	oldPeak := m.peakNetWorth
	newPeak := 0.0
	if m.globalEquity.Priced && m.globalEquity.Total > 0 {
		newPeak = m.globalEquity.Total
	}
	m.peakNetWorth = newPeak
	if newPeak > 0 {
		m.peakAt = now
	} else {
		m.peakAt = time.Time{}
	}
	m.drawdownPct = 0
	m.halted = false
	m.haltInfo = HaltInfo{}
	p := m.persist
	m.mu.Unlock()
	if p != nil {
		detail := ""
		if wasHalted {
			detail = "previous_reason=" + prev.Reason
		}
		if reason != "" {
			if detail != "" {
				detail += " "
			}
			detail += "reason=" + reason
		}
		detail += fmt.Sprintf(" peak_rebased=%.2f->%.2f", oldPeak, newPeak)
		_ = p.Audit(actor, "risk.resume", detail, now)
	}
}

func (m *Manager) Halted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.halted
}

// HaltStatus returns detailed halt information.
func (m *Manager) HaltStatus() HaltInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.halted {
		return HaltInfo{Halted: false, Resettable: true}
	}
	info := m.haltInfo
	info.Halted = true
	if info.Values != nil {
		cp := make(map[string]any, len(info.Values))
		for k, v := range info.Values {
			cp[k] = v
		}
		info.Values = cp
	}
	return info
}

// EmergencyStop halts trading and stops all bots (kill switch).
func (m *Manager) EmergencyStop(ctx context.Context) error {
	m.HaltWithReason("emergency_stop", "emergency stop requested; all bots stopped and all open orders cancelled", "system", nil)
	return m.StopAll(ctx)
}

// Start creates and starts a bot if the requested budget fits.
func (m *Manager) Start(ctx context.Context, req StartRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.halted {
		reason := m.haltInfo.Reason
		if reason == "" {
			reason = "kill_switch"
		}
		msg := m.haltInfo.Message
		if msg != "" {
			return "", fmt.Errorf("trading halted (%s): %s", reason, msg)
		}
		return "", fmt.Errorf("trading halted (%s)", reason)
	}
	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if symbol == "" {
		return "", fmt.Errorf("symbol is required")
	}
	if len(m.symbols) > 0 && !m.symbols[symbol] {
		return "", fmt.Errorf("symbol %s is not tradable; configured symbols: %s", symbol, strings.Join(m.symbolList, ", "))
	}
	req.Symbol = symbol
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
	if baseAsset != "" {
		if m.baseSymbols == nil {
			m.baseSymbols = make(map[string]string)
		}
		m.baseSymbols[strings.ToUpper(baseAsset)] = req.Symbol
	}
	if m.legacyBase && m.legacyBaseAsset == "" && baseAsset != "" {
		m.legacyBaseAsset = baseAsset
	}
	bkey := m.baseKeyLocked(baseAsset)
	availBase := m.totalBases[bkey] - m.reservedBases[bkey]
	if req.BudgetBase > availBase {
		assetLabel := baseAsset
		if assetLabel == "" {
			assetLabel = "base"
		}
		return "", fmt.Errorf("insufficient base budget %s: requested %v, available %v", assetLabel, req.BudgetBase, availBase)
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
	runID := req.RunID
	if runID == "" {
		runID = fmt.Sprintf("run-%s-%s", time.Now().UTC().Format("20060102T150405"), id)
	}
	m.bots[id] = &Record{
		ID:          id,
		RunID:       runID,
		Symbol:      req.Symbol,
		BaseAsset:   baseAsset,
		Strategy:    req.Strategy,
		ParamsJSON:  string(paramsJSON),
		BudgetQuote: req.BudgetQuote,
		BudgetBase:  req.BudgetBase,
		Interval:    req.Interval,
		RiskPolicy:  parseBotRiskPolicy(req.Params),
		CreatedAt:   time.Now(),
		Bot:         bot,
		Ledger:      ledger,
		Broker:      broker,
	}
	m.reservedQuote += req.BudgetQuote
	m.reservedBases[bkey] += req.BudgetBase

	if m.persist != nil {
		rec := m.bots[id]
		if rp, ok := m.persist.(RunPersistence); ok {
			_ = rp.SaveBotRun(rec.RunID, rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "running", m.mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		} else {
			_ = m.persist.SaveBot(rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "running", m.mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		}
		_ = m.persist.Audit("system", "bot.started", id+" run="+rec.RunID, time.Now())
	}

	return id, nil
}

// Stop stops a bot and releases its reserved budget.
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.mu.Lock()
	rec, ok := m.bots[id]
	if !ok {
		for bid, r := range m.bots {
			if r.RunID == id {
				rec, ok, id = r, true, bid
				break
			}
		}
	}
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
		if rp, ok := persist.(RunPersistence); ok {
			_ = rp.SaveBotRun(rec.RunID, rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "stopped", mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		} else {
			_ = persist.SaveBot(rec.ID, rec.Symbol, rec.Strategy, rec.ParamsJSON, "stopped", mode, rec.BudgetQuote, rec.BudgetBase, rec.CreatedAt)
		}
		_ = persist.Audit("system", "bot.stopped", id+" run="+rec.RunID, time.Now())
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

// AllocationResult reports a quote->base market allocation.
type AllocationResult struct {
	Symbol         string  `json:"symbol"`
	BaseAsset      string  `json:"baseAsset"`
	QuoteAsset     string  `json:"quoteAsset"`
	QuoteSpent     float64 `json:"quoteSpent"`
	Qty            float64 `json:"qty"`
	Price          float64 `json:"price"`
	Fee            float64 `json:"fee"`
	AvailableBase  float64 `json:"availableBase"`
	AvailableQuote float64 `json:"availableQuote"`
}

// AllocateBase market-buys base asset using quote from the free quote budget
// (used to fund the sell side of a new grid bot). It updates virtual budgets
// immediately so subsequent Start calls see the new available base.
func (m *Manager) AllocateBase(ctx context.Context, symbol string, quoteAmount float64) (AllocationResult, error) {
	if quoteAmount <= 0 {
		return AllocationResult{}, fmt.Errorf("quoteAmount must be > 0")
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	m.mu.Lock()
	if len(m.symbols) > 0 && !m.symbols[symbol] {
		allowed := append([]string(nil), m.symbolList...)
		m.mu.Unlock()
		return AllocationResult{}, fmt.Errorf("symbol %s is not tradable; configured symbols: %s", symbol, strings.Join(allowed, ", "))
	}
	m.mu.Unlock()
	baseAsset, quoteAsset := utils.ParsePair(symbol)
	if baseAsset == "" || baseAsset == symbol {
		return AllocationResult{}, fmt.Errorf("cannot parse base asset for %s", symbol)
	}
	mf := m.marketFactory(symbol)
	snap, err := mf(ctx)
	if err != nil || snap.Price <= 0 {
		return AllocationResult{}, fmt.Errorf("price for %s: %v", symbol, err)
	}
	price := snap.Price
	broker := m.brokerFactory(symbol)
	mb, ok := broker.(strategy.MarketBroker)
	if !ok {
		return AllocationResult{}, fmt.Errorf("market orders are not supported for %s", symbol)
	}
	qty := broker.Filters().RoundQuantity(quoteAmount / price)
	if qty <= 0 {
		return AllocationResult{}, fmt.Errorf("quote amount %v buys zero %s at %v", quoteAmount, baseAsset, price)
	}
	mo, err := mb.PlaceMarket(ctx, exchange.OrderSideBuy, qty)
	if err != nil {
		return AllocationResult{}, err
	}
	execPrice := mo.Price
	if execPrice <= 0 {
		execPrice = price
	}
	execQty := mo.Qty
	if execQty <= 0 {
		execQty = qty
	}
	cost := execPrice * execQty
	fee := mo.Fee
	res := AllocationResult{Symbol: symbol, BaseAsset: baseAsset, QuoteAsset: quoteAsset, QuoteSpent: cost + fee, Qty: execQty, Price: execPrice, Fee: fee}
	m.mu.Lock()
	if m.totalQuote-m.reservedQuote+1e-9 < cost+fee {
		m.mu.Unlock()
		return AllocationResult{}, fmt.Errorf("insufficient free quote for allocation: need %v, available %v", cost+fee, m.totalQuote-m.reservedQuote)
	}
	m.totalQuote -= cost + fee
	key := m.baseKeyLocked(baseAsset)
	if m.totalBases == nil {
		m.totalBases = map[string]float64{}
	}
	m.totalBases[key] += execQty
	res.AvailableBase = m.totalBases[key] - m.reservedBases[key]
	res.AvailableQuote = m.totalQuote - m.reservedQuote
	p := m.persist
	sink := m.eventSink
	m.mu.Unlock()
	if p != nil {
		_ = p.Audit("system", "base.allocated", fmt.Sprintf("%s bought %.8f %s at %.4f for %.4f %s fee=%.4f", symbol, execQty, baseAsset, execPrice, cost, quoteAsset, fee), time.Now())
	}
	if sink != nil {
		sink("base.allocated", map[string]any{"symbol": symbol, "qty": execQty, "price": execPrice, "quoteSpent": res.QuoteSpent, "fee": fee})
	}
	return res, nil
}

// FlattenResult reports a bot flatten/close-position operation.
type FlattenResult struct {
	BotID         string  `json:"botId"`
	RunID         string  `json:"runId"`
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	Price         float64 `json:"price"`
	Proceeds      float64 `json:"proceeds"`
	Fee           float64 `json:"fee"`
	RealizedGross float64 `json:"realizedGross"`
	RealizedNet   float64 `json:"realizedNet"`
	Stopped       bool    `json:"stopped"`
	Note          string  `json:"note,omitempty"`
}

// FlattenBot cancels open orders, market-sells the bot's base position, settles
// the ledger (fees/realized) and stops/archives the bot.
func (m *Manager) FlattenBot(ctx context.Context, id string) (FlattenResult, error) {
	rec, ok := m.Get(id)
	if !ok {
		return FlattenResult{}, fmt.Errorf("unknown bot %s", id)
	}
	res := FlattenResult{BotID: rec.ID, RunID: rec.RunID, Symbol: rec.Symbol}
	// Stop the loop first so no new orders appear while flattening; this also
	// calls CancelAll and unlocks funds held by resting orders.
	if err := rec.Bot.Stop(ctx); err != nil {
		return res, err
	}
	baseQty := rec.Ledger.BaseFree() + rec.Ledger.BaseLocked()
	if baseQty > 1e-12 {
		mb, ok := rec.Broker.(strategy.MarketBroker)
		if !ok {
			return res, fmt.Errorf("flatten %s: broker for %s does not support market orders", rec.ID, rec.Symbol)
		}
		f := rec.Broker.Filters()
		qty := f.RoundQuantity(baseQty)
		if qty <= 0 {
			res.Note = "position rounds to zero (dust)"
		} else {
			if err := rec.Ledger.LockBase(qty); err != nil {
				return res, err
			}
			mo, err := mb.PlaceMarket(ctx, exchange.OrderSideSell, qty)
			if err != nil {
				rec.Ledger.UnlockBase(qty)
				return res, err
			}
			price := mo.Price
			if price <= 0 {
				price = rec.Bot.MarketPrice()
			}
			if price <= 0 {
				rec.Ledger.UnlockBase(qty)
				return res, fmt.Errorf("flatten %s: market price unavailable", rec.ID)
			}
			fee := mo.Fee
			realizedBefore := rec.Ledger.Realized()
			if err := rec.Ledger.FillSell(price, qty, fee); err != nil {
				rec.Ledger.UnlockBase(qty)
				return res, err
			}
			realizedDelta := rec.Ledger.Realized() - realizedBefore
			now := time.Now()
			res.Qty = qty
			res.Price = price
			res.Proceeds = price * qty
			res.Fee = fee
			res.RealizedGross = realizedDelta
			res.RealizedNet = realizedDelta - fee
			if p := m.persistSink(); p != nil {
				if rp, ok := p.(RunPersistence); ok {
					_ = rp.SaveTradeRun(rec.RunID, rec.ID, rec.Symbol, "SELL", price, qty, fee, mo.OrderID, now)
				} else {
					_ = p.SaveTrade(rec.ID, rec.Symbol, "SELL", price, qty, fee, mo.OrderID, now)
				}
			}
		}
	}
	if err := m.Stop(ctx, id); err != nil {
		return res, err
	}
	res.Stopped = true
	now := time.Now()
	if p := m.persistSink(); p != nil {
		_ = p.Audit("system", "bot.flattened", fmt.Sprintf("%s run=%s qty=%.8f price=%.4f fee=%.4f", rec.ID, rec.RunID, res.Qty, res.Price, res.Fee), now)
	}
	m.mu.Lock()
	sink := m.eventSink
	alertSink := m.alertSink
	m.mu.Unlock()
	if sink != nil {
		sink("bot.flattened", map[string]any{
			"bot": rec.ID, "runId": rec.RunID, "symbol": rec.Symbol,
			"qty": res.Qty, "price": res.Price, "fee": res.Fee,
			"realizedGross": res.RealizedGross, "realizedNet": res.RealizedNet,
		})
	}
	if alertSink != nil {
		alertSink("info", "bot.flattened", fmt.Sprintf("%s %s qty=%.8f price=%.4f fee=%.4f realizedNet=%.4f", rec.ID, rec.Symbol, res.Qty, res.Price, res.Fee, res.RealizedNet))
	}
	return res, nil
}

// FlattenAll closes positions on all running bots (and stops them).
func (m *Manager) FlattenAll(ctx context.Context) ([]FlattenResult, error) {
	recs := m.List()
	results := make([]FlattenResult, 0, len(recs))
	var firstErr error
	for _, rec := range recs {
		res, err := m.FlattenBot(ctx, rec.ID)
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return results, firstErr
}

// EmergencyFlatten halts trading and flattens every bot position.
func (m *Manager) EmergencyFlatten(ctx context.Context) ([]FlattenResult, error) {
	m.HaltWithReason("emergency_flatten", "emergency flatten requested; closing all bot positions and halting", "system", nil)
	return m.FlattenAll(ctx)
}

// UpdateHot applies params in place when the strategy supports hot
// reconfiguration; otherwise it falls back to stop+restart (Update). The
// ledger, position and strategy tick history are preserved on hot updates.
func (m *Manager) UpdateHot(ctx context.Context, id string, params map[string]any, startPrice float64, interval time.Duration, allowRestart bool) error {
	m.mu.Lock()
	rec, ok := m.bots[id]
	if !ok {
		for bid, r := range m.bots {
			if r.RunID == id {
				rec, ok, id = r, true, bid
				break
			}
		}
	}
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("unknown bot %s", id)
	}
	merged := map[string]any{}
	if rec.ParamsJSON != "" {
		if err := json.Unmarshal([]byte(rec.ParamsJSON), &merged); err != nil || merged == nil {
			merged = map[string]any{}
		}
	}
	for k, v := range params {
		merged[k] = v
	}
	p := m.persist
	recCopy := *rec
	m.mu.Unlock()

	if err := recCopy.Bot.Reconfigure(ctx, merged); err == nil {
		paramsJSON, _ := json.Marshal(merged)
		m.mu.Lock()
		if cur, ok := m.bots[id]; ok {
			cur.ParamsJSON = string(paramsJSON)
			cur.RiskPolicy = parseBotRiskPolicy(merged)
		}
		m.mu.Unlock()
		if p != nil {
			if rp, ok := p.(RunPersistence); ok {
				_ = rp.SaveBotRun(recCopy.RunID, recCopy.ID, recCopy.Symbol, recCopy.Strategy, string(paramsJSON), "running", m.mode, recCopy.BudgetQuote, recCopy.BudgetBase, recCopy.CreatedAt)
			}
			_ = p.Audit("system", "bot.params_updated", fmt.Sprintf("%s run=%s hot=true", recCopy.ID, recCopy.RunID), time.Now())
		}
		return nil
	}
	if !allowRestart {
		return fmt.Errorf("strategy %s does not support hot parameter update", recCopy.Strategy)
	}
	return m.Update(ctx, id, params, startPrice, interval)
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
	merged := map[string]any{}
	if rec.ParamsJSON != "" {
		if err := json.Unmarshal([]byte(rec.ParamsJSON), &merged); err != nil || merged == nil {
			merged = map[string]any{}
		}
	}
	for k, v := range params {
		merged[k] = v
	}
	req := StartRequest{
		ID:          id,
		RunID:       rec.RunID,
		Symbol:      rec.Symbol,
		Strategy:    rec.Strategy,
		Params:      merged,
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
	if rec, ok := m.bots[id]; ok {
		return *rec, true
	}
	for _, rec := range m.bots {
		if rec.RunID == id {
			return *rec, true
		}
	}
	return Record{}, false
}

// BumpSeqFromIDs advances the bot sequence above every existing/archived bot id
// (called on daemon startup so bot ids/run ids are never reused).
func (m *Manager) BumpSeqFromIDs(ids []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		m.bumpSeq(strings.TrimSpace(id))
	}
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

	for _, rec := range recs {
		m.drainProtectionEvents(rec)
		if fs, ok := rec.Broker.(strategy.FillSource); ok {
			if events, err := fs.PollEvents(ctx); err == nil {
				for _, ev := range events {
					switch ev.Status {
					case exchange.OrderStatusFilled:
						realizedBefore := rec.Ledger.Realized()
						_ = rec.Bot.OnFill(ctx, strategy.Fill{
							OrderID: ev.OrderID,
							Symbol:  rec.Symbol,
							Side:    ev.Side,
							Price:   ev.Price,
							Qty:     ev.Qty,
							Fee:     ev.Fee,
						})
						if ev.Side == exchange.OrderSideSell && rec.Ledger.Realized() < realizedBefore {
							m.mu.Lock()
							m.losing[rec.ID]++
							m.mu.Unlock()
						}
						m.mu.Lock()
						feeThreshold := m.largeFeeUSD
						alertSink := m.alertSink
						m.mu.Unlock()
						if feeThreshold > 0 && ev.Fee >= feeThreshold && alertSink != nil {
							alertSink("warning", "large_fee", fmt.Sprintf("%s %s %s qty=%.8f price=%.4f fee=%.4f limit=%.4f order=%s", rec.ID, rec.Symbol, ev.Side, ev.Qty, ev.Price, ev.Fee, feeThreshold, ev.OrderID))
						}
						if p := m.persistSink(); p != nil {
							if rp, ok := p.(RunPersistence); ok {
								_ = rp.SaveTradeRun(rec.RunID, rec.ID, rec.Symbol, string(ev.Side), ev.Price, ev.Qty, ev.Fee, ev.OrderID, time.Now())
							} else {
								_ = p.SaveTrade(rec.ID, rec.Symbol, string(ev.Side), ev.Price, ev.Qty, ev.Fee, ev.OrderID, time.Now())
							}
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
		if p := m.persistSink(); p != nil {
			if rp, ok := p.(RunPersistence); ok {
				_ = rp.SaveEquityRun(rec.RunID, rec.ID, time.Now(), snap.NetWorth, snap.RealizedGross, snap.RealizedNet, snap.Unrealized, snap.Fees, 0)
			} else {
				_ = p.SaveEquity(rec.ID, time.Now(), snap.NetWorth, snap.Realized, snap.Unrealized, 0)
			}
		}
	}

	// Generic per-bot risk policy evaluation (stop-loss / take-profit / max
	// losing roundtrips / max exposure).
	var riskFlatten []struct {
		id, reason, action string
		detail             string
	}
	for _, rec := range recs {
		pol := rec.RiskPolicy
		if pol == (BotRiskPolicy{}) {
			continue
		}
		price := rec.Bot.MarketPrice()
		if price <= 0 {
			continue
		}
		snap := rec.Ledger.Snapshot(price)
		position := snap.BaseFree + snap.BaseLocked
		if position > 1e-12 && snap.CostBasis > 0 {
			avg := snap.CostBasis / position
			if pol.StopLossPct > 0 && price <= avg*(1-pol.StopLossPct/100) {
				riskFlatten = append(riskFlatten, struct{ id, reason, action, detail string }{
					rec.ID, "bot_stop_loss", "risk.bot_stop_loss",
					fmt.Sprintf("price=%.4f avgEntry=%.4f lossPct=%.2f limit=%.2f%%", price, avg, (1-price/avg)*100, pol.StopLossPct),
				})
				continue
			}
			if pol.TakeProfitPct > 0 && price >= avg*(1+pol.TakeProfitPct/100) {
				riskFlatten = append(riskFlatten, struct{ id, reason, action, detail string }{
					rec.ID, "bot_take_profit", "risk.bot_take_profit",
					fmt.Sprintf("price=%.4f avgEntry=%.4f profitPct=%.2f target=%.2f%%", price, avg, (price/avg-1)*100, pol.TakeProfitPct),
				})
				continue
			}
			if pol.MaxExposureQuote > 0 && position*price > pol.MaxExposureQuote {
				riskFlatten = append(riskFlatten, struct{ id, reason, action, detail string }{
					rec.ID, "max_exposure", "risk.bot_max_exposure",
					fmt.Sprintf("exposure=%.2f limit=%.2f", position*price, pol.MaxExposureQuote),
				})
				continue
			}
		}
		if pol.MaxLosingRoundtrips > 0 {
			m.mu.Lock()
			losing := m.losing[rec.ID]
			m.mu.Unlock()
			if losing >= pol.MaxLosingRoundtrips {
				riskFlatten = append(riskFlatten, struct{ id, reason, action, detail string }{
					rec.ID, "max_losing_roundtrips", "risk.bot_max_losing_roundtrips",
					fmt.Sprintf("losingRoundtrips=%d limit=%d", losing, pol.MaxLosingRoundtrips),
				})
			}
		}
	}
	for _, rf := range riskFlatten {
		res, err := m.FlattenBot(ctx, rf.id)
		detail := rf.detail
		if err != nil {
			detail += " flatten_error=" + err.Error()
		} else {
			detail += fmt.Sprintf(" flattenedQty=%.8f realizedNet=%.4f", res.Qty, res.RealizedNet)
		}
		if p := m.persistSink(); p != nil {
			_ = p.Audit("system", rf.action, rf.id+" "+detail, time.Now())
		}
		m.mu.Lock()
		alertSink := m.alertSink
		delete(m.losing, rf.id)
		m.mu.Unlock()
		if alertSink != nil {
			alertSink("critical", rf.action, rf.id+" "+rf.reason+": "+detail)
		}
	}

	equity, equityOK := m.computeGlobalEquity(ctx)
	now := time.Now().UTC()
	m.mu.Lock()
	m.globalEquity = equity
	if equityOK {
		if equity.Total > m.peakNetWorth {
			m.peakNetWorth = equity.Total
			m.peakAt = now
		}
		if m.peakNetWorth > 0 {
			dd := (m.peakNetWorth - equity.Total) / m.peakNetWorth * 100
			if dd < 0 {
				dd = 0
			}
			m.drawdownPct = dd
		}
	}
	limits := m.limits
	peak := m.peakNetWorth
	peakAt := m.peakAt
	ddPct := m.drawdownPct
	halted := m.halted
	sink := m.equitySink
	m.mu.Unlock()
	if sink != nil {
		sink(equity, now)
	}

	if equityOK && limits.GlobalMaxDrawdownPct > 0 && peak > 0 && !halted && ddPct > limits.GlobalMaxDrawdownPct {
		values := map[string]any{
			"drawdownPct": ddPct, "limitPct": limits.GlobalMaxDrawdownPct,
			"equity": equity.Total, "peakNetWorth": peak, "peakAt": peakAt.Format(time.RFC3339),
			"quote": equity.Quote, "baseValue": equity.BaseValue,
			"netWorth": equity.Total,
		}
		m.HaltWithReason("global_drawdown",
			fmt.Sprintf("global drawdown %.2f%% exceeded limit %.2f%% (managed equity %.2f USDT vs peak %.2f USDT)",
				ddPct, limits.GlobalMaxDrawdownPct, equity.Total, peak),
			"system", values)
		if p := m.persistSink(); p != nil {
			_ = p.Audit("system", "risk.auto_stop",
				fmt.Sprintf("%.2f%% equity=%.2f peak=%.2f", ddPct, equity.Total, peak), now)
		}
		_ = m.StopAll(ctx)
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
	Mode             string             `json:"mode,omitempty"`
	Halted           bool               `json:"halted"`
	Bots             int                `json:"bots"`
	TotalQuote       float64            `json:"totalQuote"`
	TotalBase        float64            `json:"totalBase"`
	ReservedQuote    float64            `json:"reservedQuote"`
	ReservedBase     float64            `json:"reservedBase"`
	AvailableQuote   float64            `json:"availableQuote"`
	AvailableBase    float64            `json:"availableBase"`
	BaseBalances     []AssetBalance     `json:"baseBalances,omitempty"`
	ExposureBySymbol map[string]float64 `json:"exposureBySymbol,omitempty"`
	Symbols          []string           `json:"symbols,omitempty"`
	Halt             HaltInfo           `json:"halt"`
	Portfolio        Portfolio          `json:"portfolio"`
	Limits           RiskLimits         `json:"limits"`
	PeakNetWorth     float64            `json:"peakNetWorth"`
	PeakAt           time.Time          `json:"peakAt,omitempty"`
	DrawdownPct      float64            `json:"drawdownPct"`
	GlobalEquity     GlobalEquity       `json:"globalEquity"`
	TotalBudgetPct   float64            `json:"totalBudgetPct"`
}

// Status returns the manager's current budget, risk and portfolio snapshot.
func (m *Manager) Status() RiskStatus {
	recs := m.List()
	port := m.Portfolio()
	m.mu.Lock()
	ge := m.globalEquity
	if ge.Assets != nil {
		ge.Assets = append([]EquityAsset(nil), ge.Assets...)
	}
	if ge.Unpriced != nil {
		ge.Unpriced = append([]string(nil), ge.Unpriced...)
	}
	peakAt := m.peakAt
	ddPct := m.drawdownPct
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
	ha := m.haltInfo
	if !m.halted {
		ha = HaltInfo{Halted: false, Resettable: true}
	}
	exposure := map[string]float64{}
	for _, r := range recs {
		exposure[r.Symbol] += r.BudgetQuote
	}
	syms := append([]string(nil), m.symbolList...)
	st := RiskStatus{
		Mode: m.mode, Halted: m.halted, Bots: len(recs),
		TotalQuote: m.totalQuote, TotalBase: totalBase,
		ReservedQuote: m.reservedQuote, ReservedBase: reservedBase,
		AvailableQuote: m.totalQuote - m.reservedQuote,
		AvailableBase:  availableBase, BaseBalances: balances,
		ExposureBySymbol: exposure, Symbols: syms, Halt: ha,
		Portfolio: port, Limits: m.limits, PeakNetWorth: m.peakNetWorth,
		PeakAt: peakAt, DrawdownPct: ddPct, GlobalEquity: ge,
	}
	m.mu.Unlock()
	if st.TotalQuote > 0 {
		st.TotalBudgetPct = st.ReservedQuote / st.TotalQuote * 100
	}
	return st
}
