package exec

import (
	"context"
	"fmt"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
)

// DryRunBroker is a strategy.Broker that never touches the exchange. It is used
// to exercise the engine/agent without placing real orders.
type DryRunBroker struct {
	mu      sync.Mutex
	seq     int
	orders  map[string]bool
	filters exchange.SymbolFilters
}

func NewDryRunBroker() *DryRunBroker {
	return &DryRunBroker{
		orders:  make(map[string]bool),
		filters: exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.001, MinNotional: 5},
	}
}

func (b *DryRunBroker) Filters() exchange.SymbolFilters { return b.filters }

func (b *DryRunBroker) PlaceLimit(_ context.Context, _ exchange.OrderSide, _, _ float64) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	id := fmt.Sprintf("dry-%d", b.seq)
	b.orders[id] = true
	return id, nil
}

// PlaceMarket simulates an immediate market fill at price 0 (manager fills in
// the bot's last market price).
func (b *DryRunBroker) PlaceMarket(_ context.Context, _ exchange.OrderSide, qty float64) (strategy.MarketOrder, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	return strategy.MarketOrder{OrderID: fmt.Sprintf("dry-mkt-%d", b.seq), Qty: qty}, nil
}

func (b *DryRunBroker) Cancel(_ context.Context, orderID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.orders, orderID)
	return nil
}
