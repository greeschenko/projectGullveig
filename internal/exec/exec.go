package exec

import (
	"context"
	"sync"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
)

// ExchangeBroker implements strategy.Broker on top of an exchange.Client for a
// single symbol. It lazily loads and caches the symbol's trading filters.
type ExchangeBroker struct {
	client exchange.Client
	symbol string

	mu      sync.Mutex
	filters exchange.SymbolFilters
	loaded  bool
}

func NewExchangeBroker(client exchange.Client, symbol string) *ExchangeBroker {
	return &ExchangeBroker{client: client, symbol: symbol}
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
	return o.ID, nil
}

func (b *ExchangeBroker) Cancel(ctx context.Context, orderID string) error {
	return b.client.CancelOrder(ctx, b.symbol, orderID)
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
	return map[string]func(broker strategy.Broker) strategy.Strategy{
		"grid": func(broker strategy.Broker) strategy.Strategy {
			return strategy.NewGrid(broker)
		},
	}
}
