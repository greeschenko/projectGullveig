package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"greeschenko/projectGullveig/internal/wallet"
)

// GuardedGridParams controls a grid with a causal tick-history regime guard.
// When trend or per-tick volatility over Lookback ticks exceeds limits, the
// grid cancels its orders and pauses; once conditions normalize it restarts
// centered at the current price.
type GuardedGridParams struct {
	PriceRange  float64
	GridSize    int
	TradeAmount float64
	Lookback    int
	MaxTrendPct float64
	MaxVolPct   float64
}

// GuardedGrid wraps Grid with a defensive regime filter.
type GuardedGrid struct {
	broker     Broker
	ledger     *wallet.Ledger
	gridParams map[string]any
	params     GuardedGridParams

	mu      sync.Mutex
	grid    *Grid
	prices  []float64
	paused  bool
	stopped bool
	resumes int
	pauses  int
}

func NewGuardedGrid(broker Broker) *GuardedGrid {
	return &GuardedGrid{broker: broker, params: GuardedGridParams{Lookback: 20, MaxTrendPct: 2, MaxVolPct: 0.5}}
}

func (g *GuardedGrid) Name() string { return "grid_guarded" }

func parseGuardedGridParams(p map[string]any) (GuardedGridParams, error) {
	base, err := parseGridParams(p)
	if err != nil {
		return GuardedGridParams{}, err
	}
	out := GuardedGridParams{
		PriceRange: base.PriceRange, GridSize: base.GridSize, TradeAmount: base.TradeAmount,
		Lookback: 20, MaxTrendPct: 2, MaxVolPct: 0.5,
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
	p, err := parseGuardedGridParams(params)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.params = p
	g.ledger = ledger
	g.gridParams = map[string]any{
		"priceRange": p.PriceRange, "gridSize": float64(p.GridSize), "tradeAmount": p.TradeAmount,
	}
	g.prices = nil
	if m.Price > 0 {
		g.prices = append(g.prices, m.Price)
	}
	g.paused = false
	g.stopped = false
	g.resumes, g.pauses = 0, 0
	g.grid = NewGrid(g.broker)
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
	ok := math.Abs(trendPct) <= g.params.MaxTrendPct && vol <= g.params.MaxVolPct
	switch {
	case !ok && !g.paused:
		g.paused = true
		g.pauses++
		return g.grid.CancelAll(ctx)
	case ok && g.paused:
		g.paused = false
		g.resumes++
		g.grid = NewGrid(g.broker)
		if err := g.grid.Init(ctx, m, g.gridParams, g.ledger); err != nil {
			g.paused = true
			return err
		}
	}
	return nil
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
	if g.grid != nil {
		gridState = g.grid.State()
	}
	return map[string]any{
		"grid": gridState, "paused": g.paused, "pauses": g.pauses,
		"resumes": g.resumes, "stopped": g.stopped, "prices": len(g.prices),
	}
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
