package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/wallet"
)

// GuardedGridParams controls a grid with a causal tick-history regime guard.
// When trend or per-tick volatility over Lookback ticks exceeds limits, the
// grid cancels its orders and pauses; once conditions normalize it restarts
// centered at the current price.
type GuardedGridParams struct {
	GridParams
	Lookback    int
	MaxTrendPct float64
	MaxVolPct   float64
}

// GuardedGrid wraps Grid with a defensive regime filter.
type GuardedGrid struct {
	broker            Broker
	ledger            *wallet.Ledger
	gridParams        map[string]any
	params            GuardedGridParams
	defaultProtection GridProtection

	mu           sync.Mutex
	grid         *Grid
	prices       []float64
	paused       bool
	stopped      bool
	resumes      int
	pauses       int
	events       []ProtectionEvent
	lastTrendPct float64
	lastVolPct   float64
}

func NewGuardedGrid(broker Broker) *GuardedGrid {
	return NewGuardedGridWithProtection(broker, DefaultGridProtection())
}

// NewGuardedGridWithProtection constructs a guarded grid with default grid
// protection values applied to every grid it creates.
func NewGuardedGridWithProtection(broker Broker, protection GridProtection) *GuardedGrid {
	return &GuardedGrid{
		broker:            broker,
		defaultProtection: protection,
		params:            GuardedGridParams{Lookback: 20, MaxTrendPct: 2, MaxVolPct: 0.5},
	}
}

func (g *GuardedGrid) Name() string { return "grid_guarded" }

func parseGuardedGridParams(p map[string]any) (GuardedGridParams, error) {
	return parseGuardedGridParamsWithDefaults(p, DefaultGridProtection())
}

func parseGuardedGridParamsWithDefaults(p map[string]any, def GridProtection) (GuardedGridParams, error) {
	base, err := parseGridParamsWithDefaults(p, def)
	if err != nil {
		return GuardedGridParams{}, err
	}
	out := GuardedGridParams{
		GridParams: base,
		Lookback:   20, MaxTrendPct: 2, MaxVolPct: 0.5,
	}
	if v, ok := toFloat(p["lookback"]); ok {
		out.Lookback = int(v)
	}
	if v, ok := toFloat(p["maxTrendPct"]); ok {
		out.MaxTrendPct = v
	}
	if v, ok := toFloat(p["maxVolPct"]); ok {
		out.MaxVolPct = v
	}
	if out.Lookback < 2 || out.MaxTrendPct <= 0 || out.MaxVolPct <= 0 {
		return out, fmt.Errorf("guarded grid guard params invalid (lookback>=2, maxTrendPct>0, maxVolPct>0)")
	}
	return out, nil
}

func (g *GuardedGrid) Init(ctx context.Context, m Market, params map[string]any, ledger *wallet.Ledger) error {
	p, err := parseGuardedGridParamsWithDefaults(params, g.defaultProtection)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.params = p
	g.ledger = ledger
	g.gridParams = gridParamsMap(p.GridParams)
	g.prices = nil
	if m.Price > 0 {
		g.prices = append(g.prices, m.Price)
	}
	g.paused = false
	g.stopped = false
	g.resumes, g.pauses = 0, 0
	g.events = nil
	g.grid = NewGridWithProtection(g.broker, g.defaultProtection)
	return g.grid.Init(ctx, m, g.gridParams, ledger)
}

func (g *GuardedGrid) OnTick(ctx context.Context, m Market) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || m.Price <= 0 {
		return nil
	}
	g.prices = append(g.prices, m.Price)
	if len(g.prices) > g.params.Lookback+1 {
		g.prices = g.prices[len(g.prices)-(g.params.Lookback+1):]
	}
	if len(g.prices) < g.params.Lookback+1 {
		return nil
	}
	window := g.prices
	start := window[0]
	last := window[len(window)-1]
	trendPct := 0.0
	if start > 0 {
		trendPct = (last - start) / start * 100
	}
	vol := tickVolPct(window)
	g.lastTrendPct, g.lastVolPct = trendPct, vol
	ok := math.Abs(trendPct) <= g.params.MaxTrendPct && vol <= g.params.MaxVolPct
	switch {
	case !ok && !g.paused:
		g.paused = true
		g.pauses++
		g.recordEventLocked(ProtectionEvent{
			Type: "guard.paused", Time: m.Time, Reason: "trend_or_volatility", Price: m.Price,
			ShiftsUsed: g.grid.shiftsUsedLocked(), MaxShifts: g.params.MaxShifts,
		})
		return g.grid.CancelAll(ctx)
	case ok && g.paused:
		if g.grid != nil {
			g.events = append(g.events, g.grid.DrainEvents()...)
		}
		g.paused = false
		g.resumes++
		g.grid = NewGridWithProtection(g.broker, g.defaultProtection)
		if err := g.grid.Init(ctx, m, g.gridParams, g.ledger); err != nil {
			g.paused = true
			return err
		}
		g.recordEventLocked(ProtectionEvent{
			Type: "guard.resumed", Time: m.Time, Reason: "normalized", Price: m.Price,
			ShiftsUsed: 0, MaxShifts: g.params.MaxShifts,
		})
		return nil
	}
	if g.paused || g.grid == nil {
		return nil
	}
	return g.grid.OnTick(ctx, m)
}

func (g *GuardedGrid) recordEventLocked(ev ProtectionEvent) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	g.events = append(g.events, ev)
	if len(g.events) > 200 {
		g.events = g.events[len(g.events)-200:]
	}
}

// DrainEvents returns guard and grid protection events since the last call.
func (g *GuardedGrid) DrainEvents() []ProtectionEvent {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ProtectionEvent, len(g.events))
	copy(out, g.events)
	g.events = nil
	if g.grid != nil {
		out = append(out, g.grid.DrainEvents()...)
	}
	return out
}

func tickVolPct(prices []float64) float64 {
	if len(prices) < 2 {
		return 0
	}
	var mean float64
	rets := make([]float64, 0, len(prices)-1)
	for i := 1; i < len(prices); i++ {
		if prices[i-1] == 0 {
			continue
		}
		r := (prices[i] - prices[i-1]) / prices[i-1]
		rets = append(rets, r)
		mean += r
	}
	if len(rets) == 0 {
		return 0
	}
	mean /= float64(len(rets))
	var variance float64
	for _, r := range rets {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(rets))
	return math.Sqrt(variance) * 100
}

// Recenter clears the guard pause and places a fresh grid at price.
func (g *GuardedGrid) Recenter(ctx context.Context, price float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return fmt.Errorf("grid is stopped")
	}
	if price <= 0 {
		return fmt.Errorf("price must be positive")
	}
	if g.grid != nil {
		if err := g.grid.CancelAll(ctx); err != nil {
			return err
		}
	}
	g.paused = false
	g.prices = []float64{price}
	g.grid = NewGridWithProtection(g.broker, g.defaultProtection)
	if err := g.grid.Init(ctx, Market{Price: price}, g.gridParams, g.ledger); err != nil {
		g.paused = true
		return err
	}
	now := time.Now()
	g.events = append(g.events, ProtectionEvent{
		Type: "grid.recentered", Time: now, Reason: "manual", Price: price, Center: price,
		ShiftsUsed: 0, MaxShifts: g.params.MaxShifts,
	})
	if len(g.events) > 200 {
		g.events = g.events[len(g.events)-200:]
	}
	return nil
}

func (g *GuardedGrid) OnFill(ctx context.Context, f Fill) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || g.grid == nil {
		return nil
	}
	return g.grid.OnFill(ctx, f)
}

func (g *GuardedGrid) OnCancel(ctx context.Context, orderID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.grid != nil {
		g.grid.OnCancel(ctx, orderID)
	}
}

func (g *GuardedGrid) CancelAll(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	if g.grid == nil {
		return nil
	}
	return g.grid.CancelAll(ctx)
}

func (g *GuardedGrid) State() any {
	g.mu.Lock()
	defer g.mu.Unlock()
	var gridState any
	gridPaused := false
	if g.grid != nil {
		gridState = g.grid.State()
		if gs, ok := gridState.(map[string]any); ok {
			gridPaused, _ = gs["paused"].(bool)
		}
	}
	return map[string]any{
		"grid": gridState, "paused": g.paused || gridPaused, "guardPaused": g.paused,
		"pauses": g.pauses, "resumes": g.resumes, "stopped": g.stopped, "prices": len(g.prices),
	}
}

// Reconfigure updates guard and grid params in place.
func (g *GuardedGrid) Reconfigure(ctx context.Context, params map[string]any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return fmt.Errorf("grid is stopped")
	}
	merged := map[string]any{}
	for k, v := range g.gridParams {
		merged[k] = v
	}
	for k, v := range params {
		merged[k] = v
	}
	p, err := parseGuardedGridParamsWithDefaults(merged, g.defaultProtection)
	if err != nil {
		return err
	}
	g.params = p
	g.gridParams = gridParamsMap(p.GridParams)
	if g.grid != nil {
		return g.grid.Reconfigure(ctx, g.gridParams)
	}
	return nil
}

// Telemetry returns guard metrics merged with the inner grid metrics.
func (g *GuardedGrid) Telemetry() map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]any{
		"lookback": g.params.Lookback, "maxTrendPct": g.params.MaxTrendPct, "maxVolPct": g.params.MaxVolPct,
		"guardPaused": g.paused, "pauses": g.pauses, "resumes": g.resumes,
		"pricesCount": len(g.prices), "lastTrendPct": g.lastTrendPct, "lastVolPct": g.lastVolPct,
	}
	if g.grid != nil {
		for k, v := range g.grid.Telemetry() {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	return out
}

// Describe returns a plain-language summary including the guard state.
func (g *GuardedGrid) Describe() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return "Stopped."
	}
	if g.paused {
		return fmt.Sprintf("Paused by protection guard (trend/volatility too high over last %d ticks); waiting for calmer market.", g.params.Lookback)
	}
	if g.grid != nil {
		return "Protection guard active. " + g.grid.Describe()
	}
	return "Protection guard active."
}
