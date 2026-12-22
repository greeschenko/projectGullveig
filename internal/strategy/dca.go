package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

// DCAParams controls the spot DCA + take-profit strategy.
type DCAParams struct {
	BuyQuote      float64 // quote spent per buy
	DropStepPct   float64 // next buy only after this drop from the last fill
	TakeProfitPct float64 // sell target above average entry
	BuyOnInit     bool    // place the first buy immediately
}

// DCA buys fixed quote chunks on drops and sells the accumulated position once
// the take-profit target above average entry is reached. Spot-compatible.
type DCA struct {
	broker Broker
	ledger *wallet.Ledger
	params DCAParams

	mu           sync.Mutex
	order        *OrderView
	avgEntry     float64
	qty          float64
	nextBuyPrice float64
	buys, sells  int
	stopped      bool
}

func NewDCA(broker Broker) *DCA {
	return &DCA{broker: broker, params: DCAParams{BuyQuote: 100, DropStepPct: 1, TakeProfitPct: 1.5, BuyOnInit: true}}
}

func (d *DCA) Name() string { return "dca" }

func parseDCAParams(p map[string]any) (DCAParams, error) {
	out := DCAParams{BuyQuote: 100, DropStepPct: 1, TakeProfitPct: 1.5, BuyOnInit: true}
	if v, ok := toFloat(p["buyQuote"]); ok {
		out.BuyQuote = v
	}
	if v, ok := toFloat(p["dropStepPct"]); ok {
		out.DropStepPct = v
	}
	if v, ok := toFloat(p["takeProfitPct"]); ok {
		out.TakeProfitPct = v
	}
	if v, ok := p["buyOnInit"].(bool); ok {
		out.BuyOnInit = v
	}
	if out.BuyQuote <= 0 || out.DropStepPct < 0 || out.TakeProfitPct <= 0 {
		return out, fmt.Errorf("dca params must be positive (buyQuote, takeProfitPct; dropStepPct >= 0)")
	}
	return out, nil
}

func (d *DCA) Init(ctx context.Context, m Market, params map[string]any, ledger *wallet.Ledger) error {
	p, err := parseDCAParams(params)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.params = p
	d.ledger = ledger
	d.order = nil
	d.avgEntry = 0
	d.qty = 0
	d.buys, d.sells = 0, 0
	d.stopped = false
	d.nextBuyPrice = m.Price * (1 - p.DropStepPct/100)
	if p.BuyOnInit {
		return d.placeBuyLocked(ctx, m.Price)
	}
	return nil
}

func (d *DCA) OnTick(ctx context.Context, m Market) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped || d.order != nil || m.Price <= 0 {
		return nil
	}
	if d.qty <= 1e-12 && m.Price <= d.nextBuyPrice {
		return d.placeBuyLocked(ctx, m.Price)
	}
	return nil
}

func (d *DCA) placeBuyLocked(ctx context.Context, price float64) error {
	filters := d.broker.Filters()
	price = filters.RoundPrice(price)
	qty := filters.RoundQuantity(d.params.BuyQuote / price)
	if qty <= 0 {
		return fmt.Errorf("dca buy qty rounds to zero")
	}
	if !filters.NotionalOK(price, qty) {
		return fmt.Errorf("dca buy below min notional")
	}
	if err := d.ledger.LockQuote(price * qty); err != nil {
		return err
	}
	id, err := d.broker.PlaceLimit(ctx, exchange.OrderSideBuy, price, qty)
	if err != nil {
		d.ledger.UnlockQuote(price * qty)
		return err
	}
	d.order = &OrderView{ID: id, Side: exchange.OrderSideBuy, Price: price, Qty: qty}
	return nil
}

func (d *DCA) placeSellLocked(ctx context.Context, price, qty float64) error {
	filters := d.broker.Filters()
	price = filters.RoundPrice(price)
	qty = filters.RoundQuantity(qty)
	if qty <= 0 {
		return nil
	}
	if !filters.NotionalOK(price, qty) {
		return nil
	}
	if err := d.ledger.LockBase(qty); err != nil {
		return err
	}
	id, err := d.broker.PlaceLimit(ctx, exchange.OrderSideSell, price, qty)
	if err != nil {
		d.ledger.UnlockBase(qty)
		return err
	}
	d.order = &OrderView{ID: id, Side: exchange.OrderSideSell, Price: price, Qty: qty}
	return nil
}

func (d *DCA) OnFill(ctx context.Context, f Fill) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped || d.order == nil || d.order.ID != f.OrderID {
		return nil
	}
	o := *d.order
	d.order = nil
	qty := o.Qty
	price := o.Price
	switch o.Side {
	case exchange.OrderSideBuy:
		if err := d.ledger.FillBuy(price, qty, f.Fee); err != nil {
			return err
		}
		newQty := d.qty + qty
		if newQty > 0 {
			d.avgEntry = (d.avgEntry*d.qty + price*qty) / newQty
		}
		d.qty = newQty
		d.buys++
		d.nextBuyPrice = price * (1 - d.params.DropStepPct/100)
		return d.placeSellLocked(ctx, d.avgEntry*(1+d.params.TakeProfitPct/100), d.qty)
	case exchange.OrderSideSell:
		if err := d.ledger.FillSell(price, qty, f.Fee); err != nil {
			return err
		}
		d.sells++
		d.qty -= qty
		if d.qty <= 1e-12 {
			d.qty = 0
			d.avgEntry = 0
		}
		d.nextBuyPrice = price * (1 - d.params.DropStepPct/100)
		if d.qty > 0 {
			return d.placeSellLocked(ctx, d.avgEntry*(1+d.params.TakeProfitPct/100), d.qty)
		}
	}
	return nil
}

func (d *DCA) OnCancel(_ context.Context, orderID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.order == nil || d.order.ID != orderID {
		return
	}
	if d.order.Side == exchange.OrderSideBuy {
		d.ledger.UnlockQuote(d.order.Price * d.order.Qty)
	} else {
		d.ledger.UnlockBase(d.order.Qty)
	}
	d.order = nil
}

func (d *DCA) CancelAll(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = true
	if d.order == nil {
		return nil
	}
	o := *d.order
	err := d.broker.Cancel(ctx, o.ID)
	if err == nil {
		if o.Side == exchange.OrderSideBuy {
			d.ledger.UnlockQuote(o.Price * o.Qty)
		} else {
			d.ledger.UnlockBase(o.Qty)
		}
		d.order = nil
	}
	return err
}

func (d *DCA) State() any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{
		"order": d.order, "avgEntry": d.avgEntry, "qty": d.qty,
		"nextBuyPrice": d.nextBuyPrice, "buys": d.buys, "sells": d.sells, "stopped": d.stopped,
	}
}

var _ = math.Abs

// Reconfigure updates DCA params in place without dropping position/history.
func (d *DCA) Reconfigure(_ context.Context, params map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	merged := map[string]any{
		"buyQuote": d.params.BuyQuote, "dropStepPct": d.params.DropStepPct,
		"takeProfitPct": d.params.TakeProfitPct, "buyOnInit": d.params.BuyOnInit,
	}
	for k, v := range params {
		merged[k] = v
	}
	p, err := parseDCAParams(merged)
	if err != nil {
		return err
	}
	d.params = p
	return nil
}

// Telemetry returns live DCA metrics.
func (d *DCA) Telemetry() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	tp := 0.0
	if d.qty > 1e-12 {
		tp = d.avgEntry * (1 + d.params.TakeProfitPct/100)
	}
	var order any
	if d.order != nil {
		order = map[string]any{"id": d.order.ID, "side": string(d.order.Side), "price": d.order.Price, "qty": d.order.Qty}
	}
	return map[string]any{
		"qty": d.qty, "avgEntry": d.avgEntry, "nextBuyPrice": d.nextBuyPrice,
		"takeProfitTarget": tp, "order": order, "buys": d.buys, "sells": d.sells,
		"params": map[string]any{
			"buyQuote": d.params.BuyQuote, "dropStepPct": d.params.DropStepPct,
			"takeProfitPct": d.params.TakeProfitPct, "buyOnInit": d.params.BuyOnInit,
		},
		"stopped": d.stopped,
	}
}

// Describe returns a plain-language summary of the DCA strategy state.
func (d *DCA) Describe() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return "Stopped."
	}
	if d.order != nil {
		if d.order.Side == exchange.OrderSideBuy {
			return fmt.Sprintf("Waiting for a buy order to fill at $%.2f.", d.order.Price)
		}
		return fmt.Sprintf("Holding %.6f base; take-profit sell waiting at $%.2f (+%.2f%%).", d.qty, d.order.Price, d.params.TakeProfitPct)
	}
	if d.qty > 1e-12 {
		return fmt.Sprintf("Holding %.6f base at avg $%.2f; waiting to place take-profit sell.", d.qty, d.avgEntry)
	}
	return fmt.Sprintf("Waiting to buy ~$%.0f when price drops to $%.2f (%.2f%% below last fill).", d.params.BuyQuote, d.nextBuyPrice, d.params.DropStepPct)
}
