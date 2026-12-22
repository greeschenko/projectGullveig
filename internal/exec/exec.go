package exec

import (
	"context"
	"fmt"
	"sync"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
)

// ExchangeBroker implements strategy.Broker on top of an exchange.Client for a
// single symbol. It lazily loads and caches the symbol's trading filters and
// tracks placed orders so their terminal states can be polled.
type ExchangeBroker struct {
	client exchange.Client
	symbol string

	mu      sync.Mutex
	filters exchange.SymbolFilters
	loaded  bool
	orders  map[string]trackedOrder
	feeRate float64
}

type trackedOrder struct {
	side  exchange.OrderSide
	price float64
	qty   float64
}

func NewExchangeBroker(client exchange.Client, symbol string) *ExchangeBroker {
	return &ExchangeBroker{client: client, symbol: symbol, orders: make(map[string]trackedOrder)}
}

// SetFeeRate configures the fee applied to reported fills (fraction per side).
func (b *ExchangeBroker) SetFeeRate(rate float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.feeRate = rate
}

// Filters returns the cached symbol filters, loading them on first use.
func (b *ExchangeBroker) Filters() exchange.SymbolFilters {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.loaded {
		b.loaded = true
		if f, err := b.client.GetSymbolFilters(context.Background(), b.symbol); err == nil {
			b.filters = *f
		}
	}
	return b.filters
}

func (b *ExchangeBroker) PlaceLimit(ctx context.Context, side exchange.OrderSide, price, qty float64) (string, error) {
	o, err := b.client.PlaceOrder(ctx, exchange.Order{
		Symbol:   b.symbol,
		Side:     side,
		Type:     exchange.OrderTypeLimit,
		Price:    price,
		Quantity: qty,
	})
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	b.orders[o.ID] = trackedOrder{side: side, price: price, qty: qty}
	b.mu.Unlock()
	return o.ID, nil
}

// FeeRate returns the configured per-side fee fraction.
func (b *ExchangeBroker) FeeRate() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.feeRate
}

// PlaceMarket sends an immediate market order and returns the execution price,
// quantity and estimated fee. Used for flatten/close-position operations.
func (b *ExchangeBroker) PlaceMarket(ctx context.Context, side exchange.OrderSide, qty float64) (strategy.MarketOrder, error) {
	f := b.Filters()
	qty = f.RoundQuantity(qty)
	if qty <= 0 {
		return strategy.MarketOrder{}, fmt.Errorf("market order quantity rounds to zero")
	}
	t, err := b.client.GetTicker(ctx, b.symbol)
	if err != nil {
		return strategy.MarketOrder{}, fmt.Errorf("ticker for market order: %w", err)
	}
	price := f.RoundPrice(t.Price)
	if !f.NotionalOK(price, qty) {
		return strategy.MarketOrder{}, fmt.Errorf("market order below min notional: price=%v qty=%v", price, qty)
	}
	o, err := b.client.PlaceOrder(ctx, exchange.Order{
		Symbol: b.symbol, Side: side, Type: exchange.OrderTypeMarket, Price: 0, Quantity: qty,
	})
	if err != nil {
		return strategy.MarketOrder{}, err
	}
	feeRate := b.FeeRate()
	return strategy.MarketOrder{OrderID: o.ID, Price: price, Qty: qty, Fee: price * qty * feeRate}, nil
}

func (b *ExchangeBroker) Cancel(ctx context.Context, orderID string) error {
	if err := b.client.CancelOrder(ctx, b.symbol, orderID); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.orders, orderID)
	b.mu.Unlock()
	return nil
}

// PollEvents returns terminal events (fills/cancels) for tracked orders and
// forgets them. Orders still open or temporarily unavailable are kept for the
// next poll.
func (b *ExchangeBroker) PollEvents(ctx context.Context) ([]strategy.OrderEvent, error) {
	b.mu.Lock()
	snapshot := make(map[string]trackedOrder, len(b.orders))
	for id, o := range b.orders {
		snapshot[id] = o
	}
	feeRate := b.feeRate
	b.mu.Unlock()

	var events []strategy.OrderEvent
	var done []string

	for id, t := range snapshot {
		o, err := b.client.GetOrder(ctx, id, b.symbol)
		if err != nil {
			continue // keep for retry
		}
		switch o.Status {
		case exchange.OrderStatusFilled:
			events = append(events, strategy.OrderEvent{
				OrderID: id, Status: exchange.OrderStatusFilled,
				Side: t.side, Price: t.price, Qty: t.qty,
				Fee: t.price * t.qty * feeRate,
			})
			done = append(done, id)
		case exchange.OrderStatusCanceled, exchange.OrderStatusExpired, exchange.OrderStatusRejected:
			events = append(events, strategy.OrderEvent{
				OrderID: id, Status: o.Status,
				Side: t.side, Price: t.price, Qty: t.qty,
			})
			done = append(done, id)
		}
	}

	if len(done) > 0 {
		b.mu.Lock()
		for _, id := range done {
			delete(b.orders, id)
		}
		b.mu.Unlock()
	}
	return events, nil
}

// TickerMarket returns a MarketFunc that reads the symbol's current price.
func TickerMarket(client exchange.Client, symbol string) core.MarketFunc {
	return func(ctx context.Context) (strategy.Market, error) {
		t, err := client.GetTicker(ctx, symbol)
		if err != nil {
			return strategy.Market{}, err
		}
		return strategy.Market{Symbol: symbol, Price: t.Price, Time: t.Time}, nil
	}
}

// SymbolPrice returns a PriceFunc for the API layer.
func SymbolPrice(client exchange.Client) func(ctx context.Context, symbol string) (float64, error) {
	return func(ctx context.Context, symbol string) (float64, error) {
		t, err := client.GetTicker(ctx, symbol)
		if err != nil {
			return 0, err
		}
		return t.Price, nil
	}
}

// Strategies returns the built-in strategy registry.
func Strategies() map[string]func(broker strategy.Broker) strategy.Strategy {
	return StrategiesWithProtection(strategy.DefaultGridProtection())
}

// StrategiesWithProtection returns the built-in strategy registry with custom
// default grid protection settings (from config.yaml).
func StrategiesWithProtection(protection strategy.GridProtection) map[string]func(broker strategy.Broker) strategy.Strategy {
	return map[string]func(broker strategy.Broker) strategy.Strategy{
		"grid": func(broker strategy.Broker) strategy.Strategy {
			return strategy.NewGridWithProtection(broker, protection)
		},
		"grid_guarded": func(broker strategy.Broker) strategy.Strategy {
			return strategy.NewGuardedGridWithProtection(broker, protection)
		},
		"dca":      func(broker strategy.Broker) strategy.Strategy { return strategy.NewDCA(broker) },
		"momentum": func(broker strategy.Broker) strategy.Strategy { return strategy.NewMomentum(broker) },
	}
}
