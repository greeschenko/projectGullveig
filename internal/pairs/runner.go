package pairs

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/futures"
	"greeschenko/projectGullveig/internal/kline"
)

// LiveConfig configures the pairs runner.
type LiveConfig struct {
	SymbolA   string
	SymbolB   string
	Interval  string
	Params    Params
	NotionalA float64 // USD notional of leg A
}

// RunnerState is a snapshot of the runner.
type RunnerState struct {
	Pos      int
	Z        float64
	Beta     float64
	Trades   int
	Realized float64
	LastErr  string
}

// Runner executes a pairs strategy on two legs via a futures Broker.
type Runner struct {
	broker futures.Broker
	cfg    LiveConfig

	mu       sync.Mutex
	pos      int
	z        float64
	beta     float64
	trades   int
	realized float64
	lastErr  string
	qtyA     float64
	qtyB     float64
	entryA   float64
	entryB   float64
}

func NewRunner(b futures.Broker, cfg LiveConfig) *Runner {
	return &Runner{broker: b, cfg: cfg}
}

func (r *Runner) State() RunnerState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return RunnerState{Pos: r.pos, Z: r.z, Beta: r.beta, Trades: r.trades, Realized: r.realized, LastErr: r.lastErr}
}

func (r *Runner) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.lastErr = err.Error()
	}
}

// Step fetches fresh klines, computes the causal signal and rebalances if needed.
func (r *Runner) Step(ctx context.Context) error {
	limit := r.cfg.Params.Lookback + 1
	ka, err := r.broker.Klines(ctx, r.cfg.SymbolA, r.cfg.Interval, limit)
	if err != nil {
		r.setErr(err)
		return err
	}
	kb, err := r.broker.Klines(ctx, r.cfg.SymbolB, r.cfg.Interval, limit)
	if err != nil {
		r.setErr(err)
		return err
	}
	pa, pb := kline.Align(ka, kb)
	if len(pa) < r.cfg.Params.Lookback+1 {
		err := fmt.Errorf("not enough aligned bars: %d", len(pa))
		r.setErr(err)
		return err
	}
	z, beta, ok := Signal(pa, pb, r.cfg.Params)
	if !ok {
		err := fmt.Errorf("signal unavailable")
		r.setErr(err)
		return err
	}
	priceA := pa[len(pa)-1]
	priceB := pb[len(pb)-1]

	r.mu.Lock()
	r.z, r.beta = z, beta
	cur := r.pos
	r.mu.Unlock()

	desired := cur
	switch {
	case cur == 0:
		if z >= r.cfg.Params.EntryZ {
			desired = -1
		} else if z <= -r.cfg.Params.EntryZ {
			desired = 1
		}
	case cur != 0:
		if math.Abs(z) <= r.cfg.Params.ExitZ || math.Abs(z) >= r.cfg.Params.StopZ {
			desired = 0
		}
	}

	if desired != cur {
		if err := r.rebalance(ctx, cur, desired, beta, priceA, priceB); err != nil {
			r.setErr(err)
			return err
		}
	}
	return nil
}

func (r *Runner) rebalance(ctx context.Context, cur, desired int, beta, priceA, priceB float64) error {
	// Close current position if any.
	if cur != 0 {
		sideA, sideB := exchange.OrderSideBuy, exchange.OrderSideBuy
		if cur == 1 { // long A, short B -> close: sell A, buy B
			sideA, sideB = exchange.OrderSideSell, exchange.OrderSideBuy
		} else { // short A, long B -> close: buy A, sell B
			sideA, sideB = exchange.OrderSideBuy, exchange.OrderSideSell
		}
		if _, err := r.broker.PlaceMarket(ctx, r.cfg.SymbolA, sideA, r.qtyA, true); err != nil {
			return err
		}
		if _, err := r.broker.PlaceMarket(ctx, r.cfg.SymbolB, sideB, r.qtyB, true); err != nil {
			return err
		}
		// Realized PnL (approx, at current prices).
		var pnl float64
		if cur == 1 {
			pnl = (priceA-r.entryA)*r.qtyA + (r.entryB-priceB)*r.qtyB
		} else {
			pnl = (r.entryA-priceA)*r.qtyA + (priceB-r.entryB)*r.qtyB
		}
		r.mu.Lock()
		r.realized += pnl
		r.pos = 0
		r.qtyA, r.qtyB = 0, 0
		r.mu.Unlock()
	}

	// Open desired position if any.
	if desired != 0 {
		qtyA := r.cfg.NotionalA / priceA
		qtyB := beta * r.cfg.NotionalA / priceB
		if qtyA <= 0 || qtyB <= 0 {
			return fmt.Errorf("non-positive leg qty")
		}
		sideA, sideB := exchange.OrderSideBuy, exchange.OrderSideSell
		if desired == -1 { // short spread: short A, long B
			sideA, sideB = exchange.OrderSideSell, exchange.OrderSideBuy
		}
		if _, err := r.broker.PlaceMarket(ctx, r.cfg.SymbolA, sideA, qtyA, false); err != nil {
			return err
		}
		if _, err := r.broker.PlaceMarket(ctx, r.cfg.SymbolB, sideB, qtyB, false); err != nil {
			return err
		}
		r.mu.Lock()
		r.pos = desired
		r.qtyA, r.qtyB = qtyA, qtyB
		r.entryA, r.entryB = priceA, priceB
		r.trades++
		r.mu.Unlock()
	}
	return nil
}

// SymbolPair returns the canonical "A/B" label.
func (c LiveConfig) Label() string {
	return strings.TrimSpace(c.SymbolA + "/" + c.SymbolB)
}

// Adopt syncs the runner's position with existing broker positions (e.g. after
// a restart of a persistent paper/real account).
func (r *Runner) Adopt(ctx context.Context) error {
	pa, err := r.broker.Position(ctx, r.cfg.SymbolA)
	if err != nil {
		return err
	}
	pb, err := r.broker.Position(ctx, r.cfg.SymbolB)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.qtyA = math.Abs(pa)
	r.qtyB = math.Abs(pb)
	switch {
	case pa > 0 && pb < 0:
		r.pos = 1
	case pa < 0 && pb > 0:
		r.pos = -1
	default:
		r.pos = 0
	}
	return nil
}
