package strategy

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

// GridParams controls the grid strategy.
type GridParams struct {
	PriceRange  float64
	GridSize    int
	TradeAmount float64
}

// Grid is a symmetric limit-order grid strategy. It places buy orders at and
// below a center price and sell orders above it, and places a counter order on
// the opposite side whenever one fills. All cash/inventory movements are
// settled against the bot's isolated ledger.
type Grid struct {
	broker Broker
	ledger *wallet.Ledger
	params GridParams

	mu        sync.Mutex
	orders    map[string]*OrderView
	stopped   bool
	center    float64
	halfRange float64
}

type gridLevel struct {
	price float64
	side  exchange.OrderSide
}

func NewGrid(broker Broker) *Grid {
	return &Grid{
		broker: broker,
		orders: make(map[string]*OrderView),
	}
}

func (g *Grid) Name() string { return "grid" }

func (g *Grid) Init(ctx context.Context, m Market, params map[string]any, ledger *wallet.Ledger) error {
	p, err := parseGridParams(params)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.params = p
	g.ledger = ledger
	g.orders = make(map[string]*OrderView)
	g.stopped = false
	g.center = m.Price
	g.halfRange = p.PriceRange / 2

	for _, lvl := range generateLevels(m.Price, p.PriceRange, p.GridSize) {
		if err := g.place(ctx, lvl.side, lvl.price, p.TradeAmount); err != nil {
			return err
		}
	}
	return nil
}

// OnTick currently does nothing; re-centering (shift) is handled by the bot
// runtime in a later phase.
func (g *Grid) OnTick(_ context.Context, _ Market) error {
	return nil
}

// OnFill settles a fill against the ledger and places the counter order.
func (g *Grid) OnFill(ctx context.Context, f Fill) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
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
	out := make([]OrderView, 0, len(g.orders))
	for _, o := range g.orders {
		out = append(out, *o)
	}
	return out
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
	return GridParams{PriceRange: priceRange, GridSize: int(gridSize), TradeAmount: tradeAmount}, nil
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
	default:
		return 0, false
	}
}

// Describe returns a short plain-language summary of the grid's current state.
func (g *Grid) Describe() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return "Stopped."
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
	return "Grid active: " + strings.Join(parts, ", ") + "."
}
