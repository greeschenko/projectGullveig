package strategy

import (
	"context"
	"fmt"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

// MomentumParams controls a simple spot long/flat moving-average strategy.
type MomentumParams struct {
	FastTicks    int     // fast SMA window (ticks)
	SlowTicks    int     // slow SMA window (ticks)
	TradeQuote   float64 // quote spent per entry
	ThresholdPct float64 // optional SMA crossover buffer (%)
}

// Momentum goes long when the fast SMA crosses above the slow SMA and exits to
// cash when it crosses below. Spot-compatible (never shorts).
type Momentum struct {
	broker Broker
	ledger *wallet.Ledger
	params MomentumParams

	mu      sync.Mutex
	prices  []float64
	order   *OrderView
	stopped bool
	buys    int
	sells   int
}

func NewMomentum(broker Broker) *Momentum {
	return &Momentum{broker: broker, params: MomentumParams{FastTicks: 5, SlowTicks: 20, TradeQuote: 100}}
}

func (m *Momentum) Name() string { return "momentum" }

func parseMomentumParams(p map[string]any) (MomentumParams, error) {
	out := MomentumParams{FastTicks: 5, SlowTicks: 20, TradeQuote: 100}
	if v, ok := toFloat(p["fastTicks"]); ok {
		out.FastTicks = int(v)
	}
	if v, ok := toFloat(p["slowTicks"]); ok {
		out.SlowTicks = int(v)
	}
	if v, ok := toFloat(p["tradeQuote"]); ok {
		out.TradeQuote = v
	}
	if v, ok := toFloat(p["thresholdPct"]); ok {
		out.ThresholdPct = v
	}
	if out.FastTicks < 2 || out.SlowTicks <= out.FastTicks || out.TradeQuote <= 0 || out.ThresholdPct < 0 {
		return out, fmt.Errorf("momentum params invalid: need fastTicks>=2, slowTicks>fastTicks, tradeQuote>0, thresholdPct>=0")
	}
	return out, nil
}

func (m *Momentum) Init(_ context.Context, mkt Market, params map[string]any, ledger *wallet.Ledger) error {
	p, err := parseMomentumParams(params)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.params = p
	m.ledger = ledger
	m.prices = nil
	if mkt.Price > 0 {
		m.prices = append(m.prices, mkt.Price)
	}
	m.order = nil
	m.stopped = false
	m.buys, m.sells = 0, 0
	return nil
}

func (m *Momentum) OnTick(ctx context.Context, mkt Market) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || mkt.Price <= 0 {
		return nil
	}
	m.prices = append(m.prices, mkt.Price)
	if len(m.prices) > m.params.SlowTicks {
		m.prices = m.prices[len(m.prices)-m.params.SlowTicks:]
	}
	if len(m.prices) < m.params.SlowTicks || m.order != nil {
		return nil
	}
	fast := sma(m.prices[len(m.prices)-m.params.FastTicks:])
	slow := sma(m.prices)
	thr := m.params.ThresholdPct / 100
	holding := m.ledger.BaseFree()+m.ledger.BaseLocked() > 1e-12
	filters := m.broker.Filters()
	price := filters.RoundPrice(mkt.Price)
	switch {
	case !holding && fast > slow*(1+thr):
		qty := filters.RoundQuantity(m.params.TradeQuote / price)
		if qty <= 0 || !filters.NotionalOK(price, qty) {
			return nil
		}
		if err := m.ledger.LockQuote(price * qty); err != nil {
			return nil
		}
		id, err := m.broker.PlaceLimit(ctx, exchange.OrderSideBuy, price, qty)
		if err != nil {
			m.ledger.UnlockQuote(price * qty)
			return err
		}
		m.order = &OrderView{ID: id, Side: exchange.OrderSideBuy, Price: price, Qty: qty}
	case holding && fast < slow*(1-thr):
		qty := filters.RoundQuantity(m.ledger.BaseFree())
		if qty <= 0 || !filters.NotionalOK(price, qty) {
			return nil
		}
		if err := m.ledger.LockBase(qty); err != nil {
			return nil
		}
		id, err := m.broker.PlaceLimit(ctx, exchange.OrderSideSell, price, qty)
		if err != nil {
			m.ledger.UnlockBase(qty)
			return err
		}
		m.order = &OrderView{ID: id, Side: exchange.OrderSideSell, Price: price, Qty: qty}
	}
	return nil
}

func (m *Momentum) OnFill(_ context.Context, f Fill) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || m.order == nil || m.order.ID != f.OrderID {
		return nil
	}
	o := *m.order
	m.order = nil
	if o.Side == exchange.OrderSideBuy {
		m.buys++
		return m.ledger.FillBuy(o.Price, o.Qty, f.Fee)
	}
	m.sells++
	return m.ledger.FillSell(o.Price, o.Qty, f.Fee)
}

func (m *Momentum) OnCancel(_ context.Context, orderID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.order == nil || m.order.ID != orderID {
		return
	}
	if m.order.Side == exchange.OrderSideBuy {
		m.ledger.UnlockQuote(m.order.Price * m.order.Qty)
	} else {
		m.ledger.UnlockBase(m.order.Qty)
	}
	m.order = nil
}

func (m *Momentum) CancelAll(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	if m.order == nil {
		return nil
	}
	o := *m.order
	err := m.broker.Cancel(ctx, o.ID)
	if err == nil {
		if o.Side == exchange.OrderSideBuy {
			m.ledger.UnlockQuote(o.Price * o.Qty)
		} else {
			m.ledger.UnlockBase(o.Qty)
		}
		m.order = nil
	}
	return err
}

func (m *Momentum) State() any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return map[string]any{
		"prices": len(m.prices), "order": m.order, "buys": m.buys, "sells": m.sells, "stopped": m.stopped,
	}
}

func sma(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

// Reconfigure updates momentum params in place, preserving tick history and
// any open order/position.
func (m *Momentum) Reconfigure(_ context.Context, params map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	merged := map[string]any{
		"fastTicks": float64(m.params.FastTicks), "slowTicks": float64(m.params.SlowTicks),
		"tradeQuote": m.params.TradeQuote, "thresholdPct": m.params.ThresholdPct,
	}
	for k, v := range params {
		merged[k] = v
	}
	p, err := parseMomentumParams(merged)
	if err != nil {
		return err
	}
	m.params = p
	if len(m.prices) > p.SlowTicks {
		m.prices = m.prices[len(m.prices)-p.SlowTicks:]
	}
	return nil
}

// Telemetry returns live momentum metrics (SMAs, cross distance, position).
func (m *Momentum) Telemetry() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	var fast, slow float64
	if len(m.prices) >= m.params.SlowTicks {
		fast = sma(m.prices[len(m.prices)-m.params.FastTicks:])
		slow = sma(m.prices)
	} else if len(m.prices) > 0 {
		slow = sma(m.prices)
		fast = slow
	}
	dist := 0.0
	if slow > 0 {
		dist = (fast/slow - 1) * 100
	}
	holding := m.ledger != nil && m.ledger.BaseFree()+m.ledger.BaseLocked() > 1e-12
	var order any
	if m.order != nil {
		order = map[string]any{"id": m.order.ID, "side": string(m.order.Side), "price": m.order.Price, "qty": m.order.Qty}
	}
	return map[string]any{
		"fastSMA": fast, "slowSMA": slow, "pricesCount": len(m.prices),
		"distanceToCrossPct": dist, "holding": holding, "order": order,
		"buys": m.buys, "sells": m.sells,
		"params": map[string]any{
			"fastTicks": m.params.FastTicks, "slowTicks": m.params.SlowTicks,
			"tradeQuote": m.params.TradeQuote, "thresholdPct": m.params.ThresholdPct,
		},
		"stopped": m.stopped,
	}
}

// Describe returns a plain-language summary of the momentum strategy state.
func (m *Momentum) Describe() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return "Stopped."
	}
	if m.order != nil {
		if m.order.Side == exchange.OrderSideBuy {
			return fmt.Sprintf("Bullish crossover — buying about $%.0f at $%.4f.", m.params.TradeQuote, m.order.Price)
		}
		return fmt.Sprintf("Bearish crossover — selling position at $%.4f.", m.order.Price)
	}
	holding := m.ledger != nil && m.ledger.BaseFree()+m.ledger.BaseLocked() > 1e-12
	if holding {
		return "Holding position; waiting for a bearish crossover to move to cash."
	}
	return fmt.Sprintf("Flat; waiting for fast SMA (%.0f ticks) to cross above slow SMA (%.0f ticks).", float64(m.params.FastTicks), float64(m.params.SlowTicks))
}
