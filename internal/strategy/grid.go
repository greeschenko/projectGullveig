package strategy

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

// GridParams controls the grid strategy and its protection mechanism.
type GridParams struct {
	PriceRange  float64
	GridSize    int
	TradeAmount float64
	GridProtection
}

// Grid is a symmetric limit-order grid strategy. It places buy orders at and
// below a center price and sell orders above it, and places a counter order on
// the opposite side whenever one fills. All cash/inventory movements are
// settled against the bot's isolated ledger.
//
// Grid also owns the legacy protection controller: it recenters the grid when
// price leaves [center ± multiplier*range], shifts on drawdown above maxLoss
// (with a cooldown and a shift budget), and pauses after maxShifts until price
// moves significantly or the pause duration elapses.
type Grid struct {
	broker            Broker
	ledger            *wallet.Ledger
	params            GridParams
	defaultProtection GridProtection
	now               func() time.Time

	mu               sync.Mutex
	orders           map[string]*OrderView
	stopped          bool
	paused           bool
	pauseReason      string
	pausePrice       float64
	pauseSince       time.Time
	center           float64
	halfRange        float64
	shiftsUsed       int
	lastShiftAt      time.Time
	peakProfit       float64
	currentDrawdown  float64
	lastPrice        float64
	effectiveMaxLoss float64
	events           []ProtectionEvent
}

type gridLevel struct {
	price float64
	side  exchange.OrderSide
}

func NewGrid(broker Broker) *Grid {
	return NewGridWithProtection(broker, DefaultGridProtection())
}

// NewGridWithProtection constructs a grid with explicit default protection
// values (used to apply config.yaml settings to bots that omit overrides).
func NewGridWithProtection(broker Broker, protection GridProtection) *Grid {
	return &Grid{
		broker:            broker,
		orders:            make(map[string]*OrderView),
		defaultProtection: protection,
		now:               time.Now,
	}
}

func (g *Grid) Name() string { return "grid" }

func (g *Grid) Init(ctx context.Context, m Market, params map[string]any, ledger *wallet.Ledger) error {
	p, err := parseGridParamsWithDefaults(params, g.defaultProtection)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.params = p
	g.ledger = ledger
	g.orders = make(map[string]*OrderView)
	g.stopped = false
	g.paused = false
	g.pauseReason = ""
	g.pausePrice = 0
	g.pauseSince = time.Time{}
	g.shiftsUsed = 0
	g.lastShiftAt = time.Time{}
	g.peakProfit = 0
	g.currentDrawdown = 0
	g.lastPrice = m.Price
	g.events = nil
	g.center = m.Price
	g.halfRange = p.PriceRange / 2
	g.effectiveMaxLoss = p.MaxLoss
	if p.MaxLossPct > 0 && ledger != nil {
		g.effectiveMaxLoss = ledger.InitialWorth() * p.MaxLossPct / 100
	}
	return g.placeGridLocked(ctx, m.Price)
}

// OnTick evaluates the grid protection rules:
//   - drawdown > MaxLoss -> shift (respecting MinShiftInterval and MaxShifts),
//     or pause when the shift budget is exhausted;
//   - |price - center| > ShiftThresholdMultiplier * PriceRange -> recenter;
//   - while paused, resume on a significant price move from the pause price
//     or once PauseDuration elapses, resetting the shift budget.
func (g *Grid) OnTick(ctx context.Context, m Market) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || g.params.PriceRange <= 0 || m.Price <= 0 {
		return nil
	}
	price := m.Price
	now := m.Time
	if now.IsZero() {
		if g.now != nil {
			now = g.now()
		}
		if now.IsZero() {
			now = time.Now()
		}
	}
	g.lastPrice = price
	profit := g.currentProfitLocked(price)
	if profit > g.peakProfit {
		g.peakProfit = profit
	}
	drawdown := g.peakProfit - profit
	if drawdown < 0 {
		drawdown = 0
	}
	g.currentDrawdown = drawdown

	if g.paused {
		if reason, ok := g.resumeReasonLocked(price, now); ok {
			return g.resumeLocked(ctx, price, now, profit, reason)
		}
		return nil
	}

	if g.effectiveMaxLoss > 0 && drawdown > g.effectiveMaxLoss {
		if g.shiftsExhaustedLocked() {
			return g.pauseLocked(ctx, price, now, "max_shifts")
		}
		if !g.cooldownElapsedLocked(now) {
			return nil
		}
		return g.shiftLocked(ctx, price, now, "max_loss", profit)
	}

	if g.params.ShiftThresholdMultiplier > 0 {
		threshold := g.params.ShiftThresholdMultiplier * g.params.PriceRange
		if math.Abs(price-g.center) > threshold {
			if g.shiftsExhaustedLocked() {
				return g.pauseLocked(ctx, price, now, "max_shifts")
			}
			return g.shiftLocked(ctx, price, now, "price_move", profit)
		}
	}
	return nil
}

func (g *Grid) currentProfitLocked(price float64) float64 {
	if g.ledger == nil {
		return 0
	}
	return g.ledger.NetWorth(price) - g.ledger.InitialWorth()
}

func (g *Grid) shiftsExhaustedLocked() bool {
	return g.params.MaxShifts > 0 && g.shiftsUsed >= g.params.MaxShifts
}

func (g *Grid) cooldownElapsedLocked(now time.Time) bool {
	if g.params.MinShiftInterval <= 0 || g.lastShiftAt.IsZero() {
		return true
	}
	return now.Sub(g.lastShiftAt) >= g.params.MinShiftInterval
}

func (g *Grid) resumeReasonLocked(price float64, now time.Time) (string, bool) {
	if g.params.PriceChangeThreshold > 0 && g.pausePrice > 0 {
		change := math.Abs(price-g.pausePrice) / g.pausePrice
		if change > g.params.PriceChangeThreshold {
			return "price_move", true
		}
	}
	if g.params.PauseDuration > 0 && !g.pauseSince.IsZero() && now.Sub(g.pauseSince) >= g.params.PauseDuration {
		return "pause_elapsed", true
	}
	return "", false
}

func (g *Grid) shiftLocked(ctx context.Context, price float64, now time.Time, reason string, profit float64) error {
	if err := g.cancelOrdersLocked(ctx); err != nil {
		return err
	}
	g.center = price
	g.halfRange = g.params.PriceRange / 2
	g.shiftsUsed++
	g.lastShiftAt = now
	g.peakProfit = profit
	g.currentDrawdown = 0
	if err := g.placeGridLocked(ctx, price); err != nil {
		return err
	}
	g.recordEventLocked(ProtectionEvent{
		Type: "grid.shifted", Time: now, Reason: reason, Price: price, Center: g.center,
		Drawdown: g.currentDrawdown, MaxLoss: g.effectiveMaxLoss,
		ShiftsUsed: g.shiftsUsed, MaxShifts: g.params.MaxShifts,
	})
	return nil
}

func (g *Grid) pauseLocked(ctx context.Context, price float64, now time.Time, reason string) error {
	if err := g.cancelOrdersLocked(ctx); err != nil {
		return err
	}
	g.paused = true
	g.pauseReason = reason
	g.pausePrice = price
	g.pauseSince = now
	g.recordEventLocked(ProtectionEvent{
		Type: "grid.paused", Time: now, Reason: reason, Price: price, Center: g.center,
		PausePrice: price, Drawdown: g.currentDrawdown, MaxLoss: g.effectiveMaxLoss,
		ShiftsUsed: g.shiftsUsed, MaxShifts: g.params.MaxShifts,
	})
	return nil
}

func (g *Grid) resumeLocked(ctx context.Context, price float64, now time.Time, profit float64, reason string) error {
	if err := g.cancelOrdersLocked(ctx); err != nil {
		return err
	}
	g.paused = false
	g.pauseReason = ""
	g.pausePrice = 0
	g.pauseSince = time.Time{}
	g.shiftsUsed = 0
	g.lastShiftAt = now
	g.peakProfit = profit
	g.currentDrawdown = 0
	g.center = price
	g.halfRange = g.params.PriceRange / 2
	if err := g.placeGridLocked(ctx, price); err != nil {
		g.paused = true
		return err
	}
	g.recordEventLocked(ProtectionEvent{
		Type: "grid.resumed", Time: now, Reason: reason, Price: price, Center: g.center,
		ShiftsUsed: 0, MaxShifts: g.params.MaxShifts, MaxLoss: g.effectiveMaxLoss,
	})
	return nil
}

func (g *Grid) shiftsUsedLocked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.shiftsUsed
}

func (g *Grid) recordEventLocked(ev ProtectionEvent) {
	if ev.Time.IsZero() && g.now != nil {
		ev.Time = g.now()
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	g.events = append(g.events, ev)
	if len(g.events) > 200 {
		g.events = g.events[len(g.events)-200:]
	}
}

// DrainEvents returns protection events since the last call.
func (g *Grid) DrainEvents() []ProtectionEvent {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.drainEventsLocked()
}

func (g *Grid) drainEventsLocked() []ProtectionEvent {
	if len(g.events) == 0 {
		return nil
	}
	out := make([]ProtectionEvent, len(g.events))
	copy(out, g.events)
	g.events = nil
	return out
}

// Recenter cancels all open orders and places a fresh grid at price, clearing
// any pause and resetting the shift budget. Used by manual recovery actions.
func (g *Grid) Recenter(ctx context.Context, price float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return fmt.Errorf("grid is stopped")
	}
	if price <= 0 {
		return fmt.Errorf("price must be positive")
	}
	if err := g.cancelOrdersLocked(ctx); err != nil {
		return err
	}
	now := time.Now()
	if g.now != nil {
		now = g.now()
	}
	profit := g.currentProfitLocked(price)
	g.center = price
	g.halfRange = g.params.PriceRange / 2
	g.paused = false
	g.pauseReason = ""
	g.pausePrice = 0
	g.pauseSince = time.Time{}
	g.shiftsUsed = 0
	g.lastShiftAt = now
	g.peakProfit = profit
	g.currentDrawdown = 0
	g.lastPrice = price
	if err := g.placeGridLocked(ctx, price); err != nil {
		return err
	}
	g.recordEventLocked(ProtectionEvent{
		Type: "grid.recentered", Time: now, Reason: "manual", Price: price, Center: price,
		ShiftsUsed: 0, MaxShifts: g.params.MaxShifts, MaxLoss: g.effectiveMaxLoss,
	})
	return nil
}

func (g *Grid) placeGridLocked(ctx context.Context, center float64) error {
	for _, lvl := range generateLevels(center, g.params.PriceRange, g.params.GridSize) {
		if err := g.place(ctx, lvl.side, lvl.price, g.params.TradeAmount); err != nil {
			return err
		}
	}
	return nil
}

// OnFill settles a fill against the ledger and places the counter order.
func (g *Grid) OnFill(ctx context.Context, f Fill) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || g.paused {
		return nil
	}
	o, ok := g.orders[f.OrderID]
	if !ok {
		return nil // unknown order, ignore
	}
	delete(g.orders, f.OrderID)

	step := g.params.PriceRange / float64(g.params.GridSize)
	switch o.Side {
	case exchange.OrderSideBuy:
		if err := g.ledger.FillBuy(o.Price, o.Qty, f.Fee); err != nil {
			return err
		}
		// Exit one step up; extend the ladder one step down (both non-crossing).
		g.tryPlace(ctx, exchange.OrderSideSell, o.Price+step, o.Qty)
		g.tryPlace(ctx, exchange.OrderSideBuy, o.Price-step, o.Qty)
	case exchange.OrderSideSell:
		if err := g.ledger.FillSell(o.Price, o.Qty, f.Fee); err != nil {
			return err
		}
		g.tryPlace(ctx, exchange.OrderSideBuy, o.Price-step, o.Qty)
		g.tryPlace(ctx, exchange.OrderSideSell, o.Price+step, o.Qty)
	}
	return nil
}

// tryPlace places an order at price if it is within grid bounds and no order
// (any side) already rests at that price. Errors (e.g. budget) are ignored.
func (g *Grid) tryPlace(ctx context.Context, side exchange.OrderSide, price, qty float64) {
	price = g.broker.Filters().RoundPrice(price)
	if price < g.center-g.halfRange || price > g.center+g.halfRange {
		return
	}
	if g.hasPrice(price) {
		return
	}
	_ = g.place(ctx, side, price, qty)
}

func (g *Grid) hasPrice(price float64) bool {
	for _, o := range g.orders {
		if o.Price == price {
			return true
		}
	}
	return false
}

func (g *Grid) State() any {
	g.mu.Lock()
	defer g.mu.Unlock()
	orders := make([]OrderView, 0, len(g.orders))
	for _, o := range g.orders {
		orders = append(orders, *o)
	}
	return map[string]any{
		"orders":                   orders,
		"center":                   g.center,
		"halfRange":                g.halfRange,
		"paused":                   g.paused,
		"pauseReason":              g.pauseReason,
		"pausePrice":               g.pausePrice,
		"shiftsUsed":               g.shiftsUsed,
		"maxShifts":                g.params.MaxShifts,
		"maxLoss":                  g.effectiveMaxLoss,
		"maxLossPct":               g.params.MaxLossPct,
		"drawdown":                 g.currentDrawdown,
		"peakProfit":               g.peakProfit,
		"price":                    g.lastPrice,
		"stopped":                  g.stopped,
		"priceChangeThreshold":     g.params.PriceChangeThreshold,
		"pauseDurationSec":         g.params.PauseDuration.Seconds(),
		"shiftThresholdMultiplier": g.params.ShiftThresholdMultiplier,
		"minShiftIntervalSec":      g.params.MinShiftInterval.Seconds(),
	}
}

// OnCancel releases the funds reserved for a cancelled/expired order.
func (g *Grid) OnCancel(_ context.Context, orderID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	o, ok := g.orders[orderID]
	if !ok {
		return
	}
	delete(g.orders, orderID)
	if o.Side == exchange.OrderSideBuy {
		g.ledger.UnlockQuote(o.Price * o.Qty)
	} else {
		g.ledger.UnlockBase(o.Qty)
	}
}

// CancelAll cancels every open order and releases reserved funds. After this,
// the grid is stopped and will ignore any further fills so no counter orders
// can be placed post-shutdown.
func (g *Grid) CancelAll(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	return g.cancelOrdersLocked(ctx)
}

func (g *Grid) cancelOrdersLocked(ctx context.Context) error {
	var firstErr error
	for id, o := range g.orders {
		if err := g.broker.Cancel(ctx, id); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if o.Side == exchange.OrderSideBuy {
			g.ledger.UnlockQuote(o.Price * o.Qty)
		} else {
			g.ledger.UnlockBase(o.Qty)
		}
		delete(g.orders, id)
	}
	return firstErr
}

func (g *Grid) place(ctx context.Context, side exchange.OrderSide, price, qty float64) error {
	filters := g.broker.Filters()
	price = filters.RoundPrice(price)
	qty = filters.RoundQuantity(qty)
	if qty <= 0 {
		return nil
	}

	if side == exchange.OrderSideBuy {
		if err := g.ledger.LockQuote(price * qty); err != nil {
			return err
		}
	} else {
		if err := g.ledger.LockBase(qty); err != nil {
			return err
		}
	}

	id, err := g.broker.PlaceLimit(ctx, side, price, qty)
	if err != nil {
		if side == exchange.OrderSideBuy {
			g.ledger.UnlockQuote(price * qty)
		} else {
			g.ledger.UnlockBase(qty)
		}
		return err
	}

	g.orders[id] = &OrderView{ID: id, Side: side, Price: price, Qty: qty}
	return nil
}

func generateLevels(centerPrice, priceRange float64, gridSize int) []gridLevel {
	step := priceRange / float64(gridSize)
	levels := make([]gridLevel, 0, gridSize+1)
	for i := 0; i <= gridSize; i++ {
		shifted := i - gridSize/2
		price := centerPrice + float64(shifted)*step
		side := exchange.OrderSideBuy
		if shifted > 0 {
			side = exchange.OrderSideSell
		}
		levels = append(levels, gridLevel{price: price, side: side})
	}
	return levels
}

func parseGridParams(p map[string]any) (GridParams, error) {
	return parseGridParamsWithDefaults(p, DefaultGridProtection())
}

func parseGridParamsWithDefaults(p map[string]any, def GridProtection) (GridParams, error) {
	priceRange, ok := toFloat(p["priceRange"])
	if !ok {
		return GridParams{}, fmt.Errorf("missing or invalid priceRange")
	}
	gridSize, ok := toFloat(p["gridSize"])
	if !ok {
		return GridParams{}, fmt.Errorf("missing or invalid gridSize")
	}
	tradeAmount, ok := toFloat(p["tradeAmount"])
	if !ok {
		return GridParams{}, fmt.Errorf("missing or invalid tradeAmount")
	}
	if priceRange <= 0 || gridSize <= 0 || tradeAmount <= 0 {
		return GridParams{}, fmt.Errorf("grid params must be positive")
	}
	out := GridParams{
		PriceRange: priceRange, GridSize: int(gridSize), TradeAmount: tradeAmount,
		GridProtection: def,
	}
	if raw, exists := p["maxLoss"]; exists && raw != nil {
		v, ok := toFloat(raw)
		if !ok || v < 0 {
			return GridParams{}, fmt.Errorf("invalid maxLoss")
		}
		out.MaxLoss = v
	}
	if raw, exists := p["maxLossPct"]; exists && raw != nil {
		v, ok := toFloat(raw)
		if !ok || v < 0 {
			return GridParams{}, fmt.Errorf("invalid maxLossPct")
		}
		out.MaxLossPct = v
	}
	if raw, exists := p["maxShifts"]; exists && raw != nil {
		v, ok := toFloat(raw)
		if !ok || v < 0 {
			return GridParams{}, fmt.Errorf("invalid maxShifts")
		}
		out.MaxShifts = int(v)
	}
	if raw, exists := p["priceChangeThreshold"]; exists && raw != nil {
		v, ok := toFloat(raw)
		if !ok || v < 0 {
			return GridParams{}, fmt.Errorf("invalid priceChangeThreshold")
		}
		out.PriceChangeThreshold = v
	}
	if raw, exists := p["shiftThresholdMultiplier"]; exists && raw != nil {
		v, ok := toFloat(raw)
		if !ok || v < 0 {
			return GridParams{}, fmt.Errorf("invalid shiftThresholdMultiplier")
		}
		out.ShiftThresholdMultiplier = v
	}
	if d, present, err := parseDurationParam(p, "pauseDuration", "pauseDurationSeconds"); err != nil {
		return GridParams{}, err
	} else if present {
		out.PauseDuration = d
	}
	if d, present, err := parseDurationParam(p, "minShiftInterval", "minShiftIntervalSeconds"); err != nil {
		return GridParams{}, err
	} else if present {
		out.MinShiftInterval = d
	}
	return out, nil
}

// parseDurationParam accepts Go duration strings ("15m") or numbers in
// seconds under the primary or the *Seconds alias key.
func parseDurationParam(p map[string]any, key, secondsKey string) (time.Duration, bool, error) {
	raw, exists := p[key]
	if !exists || raw == nil {
		raw, exists = p[secondsKey]
	}
	if !exists || raw == nil {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return 0, false, nil
		}
		if d, err := time.ParseDuration(v); err == nil {
			if d < 0 {
				return 0, false, fmt.Errorf("invalid %s", key)
			}
			return d, true, nil
		}
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return time.Duration(f * float64(time.Second)), true, nil
		}
		return 0, false, fmt.Errorf("invalid %s", key)
	default:
		f, ok := toFloat(raw)
		if !ok || f < 0 {
			return 0, false, fmt.Errorf("invalid %s", key)
		}
		return time.Duration(f * float64(time.Second)), true, nil
	}
}

func gridParamsMap(p GridParams) map[string]any {
	return map[string]any{
		"priceRange":               p.PriceRange,
		"gridSize":                 float64(p.GridSize),
		"tradeAmount":              p.TradeAmount,
		"maxLoss":                  p.MaxLoss,
		"maxLossPct":               p.MaxLossPct,
		"maxShifts":                float64(p.MaxShifts),
		"pauseDuration":            p.PauseDuration.Seconds(),
		"priceChangeThreshold":     p.PriceChangeThreshold,
		"shiftThresholdMultiplier": p.ShiftThresholdMultiplier,
		"minShiftInterval":         p.MinShiftInterval.Seconds(),
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	default:
		return 0, false
	}
}

// Reconfigure applies new params in place. Protection changes are always hot;
// grid geometry changes rebuild resting orders while keeping the ledger.
func (g *Grid) Reconfigure(ctx context.Context, params map[string]any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return fmt.Errorf("grid is stopped")
	}
	merged := gridParamsMap(g.params)
	for k, v := range params {
		merged[k] = v
	}
	p, err := parseGridParamsWithDefaults(merged, g.defaultProtection)
	if err != nil {
		return err
	}
	geomChanged := p.PriceRange != g.params.PriceRange || p.GridSize != g.params.GridSize || p.TradeAmount != g.params.TradeAmount
	g.params = p
	if p.MaxLossPct > 0 && g.ledger != nil {
		g.effectiveMaxLoss = g.ledger.InitialWorth() * p.MaxLossPct / 100
	} else {
		g.effectiveMaxLoss = p.MaxLoss
	}
	if geomChanged {
		if err := g.cancelOrdersLocked(ctx); err != nil {
			return err
		}
		center := g.lastPrice
		if center <= 0 {
			center = g.center
		}
		g.center = center
		g.halfRange = p.PriceRange / 2
		return g.placeGridLocked(ctx, center)
	}
	return nil
}

// Telemetry returns live grid protection/grid metrics.
func (g *Grid) Telemetry() map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return map[string]any{
		"center": g.center, "halfRange": g.halfRange, "orders": len(g.orders),
		"paused": g.paused, "pauseReason": g.pauseReason, "pausePrice": g.pausePrice,
		"shiftsUsed": g.shiftsUsed, "maxShifts": g.params.MaxShifts,
		"drawdown": g.currentDrawdown, "maxLoss": g.effectiveMaxLoss, "maxLossPct": g.params.MaxLossPct,
		"peakProfit": g.peakProfit, "lastPrice": g.lastPrice,
		"priceChangeThreshold":     g.params.PriceChangeThreshold,
		"pauseDurationSec":         g.params.PauseDuration.Seconds(),
		"shiftThresholdMultiplier": g.params.ShiftThresholdMultiplier,
		"minShiftIntervalSec":      g.params.MinShiftInterval.Seconds(),
		"stopped":                  g.stopped,
	}
}

// Describe returns a short plain-language summary of the grid's current state.
func (g *Grid) Describe() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return "Stopped."
	}
	if g.paused {
		reason := "maximum grid shifts reached"
		var waits []string
		if g.params.PriceChangeThreshold > 0 && g.pausePrice > 0 {
			waits = append(waits, fmt.Sprintf("price moves %.2f%% from $%.2f", g.params.PriceChangeThreshold*100, g.pausePrice))
		}
		if g.params.PauseDuration > 0 && !g.pauseSince.IsZero() {
			waits = append(waits, fmt.Sprintf("%s passes", shortDuration(g.params.PauseDuration)))
		}
		waitText := "market calms down"
		if len(waits) > 0 {
			waitText = strings.Join(waits, " or ")
		}
		return fmt.Sprintf("Paused by grid protection (%s); waiting until %s before restarting.", reason, waitText)
	}
	if len(g.orders) == 0 {
		return "Running, no open orders."
	}
	var buys, sells []float64
	for _, o := range g.orders {
		if o.Side == exchange.OrderSideBuy {
			buys = append(buys, o.Price)
		} else {
			sells = append(sells, o.Price)
		}
	}
	parts := []string{fmt.Sprintf("%d open orders", len(g.orders))}
	if len(buys) > 0 {
		minB := buys[0]
		for _, p := range buys[1:] {
			if p < minB {
				minB = p
			}
		}
		parts = append(parts, fmt.Sprintf("%d buy orders from $%.2f", len(buys), minB))
	}
	if len(sells) > 0 {
		maxS := sells[0]
		for _, p := range sells[1:] {
			if p > maxS {
				maxS = p
			}
		}
		parts = append(parts, fmt.Sprintf("%d sell orders up to $%.2f", len(sells), maxS))
	}
	out := "Grid active: " + strings.Join(parts, ", ") + "."
	if g.params.MaxShifts > 0 {
		out += fmt.Sprintf(" Shifts: %d/%d.", g.shiftsUsed, g.params.MaxShifts)
	} else if g.shiftsUsed > 0 {
		out += fmt.Sprintf(" Shifts: %d.", g.shiftsUsed)
	}
	return out
}
