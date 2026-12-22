package strategy

import (
	"context"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

// Market is a point-in-time view of a trading symbol.
type Market struct {
	Symbol string
	Price  float64
	Time   time.Time
}

// OrderView describes an active order as seen by a strategy.
type OrderView struct {
	ID    string
	Side  exchange.OrderSide
	Price float64
	Qty   float64
}

// Broker is the execution interface a strategy uses to place and cancel
// orders. It hides the exchange client, applies filters and (in the real
// implementation) records fills against the bot's ledger.
type Broker interface {
	PlaceLimit(ctx context.Context, side exchange.OrderSide, price, qty float64) (string, error)
	Cancel(ctx context.Context, orderID string) error
	Filters() exchange.SymbolFilters
}

// MarketOrder is the result of an immediate market order used by flattening.
type MarketOrder struct {
	OrderID string
	Price   float64
	Qty     float64
	Fee     float64
}

// MarketBroker is an optional Broker capability: place an immediate market
// order and return the executed price/fee. Used for flatten/close positions.
type MarketBroker interface {
	PlaceMarket(ctx context.Context, side exchange.OrderSide, qty float64) (MarketOrder, error)
}

// Fill is a completed order event delivered to a strategy.
type Fill struct {
	OrderID string
	Symbol  string
	Side    exchange.OrderSide
	Price   float64
	Qty     float64
	Fee     float64
}

// Strategy is a pluggable trading strategy. Implementations must be safe to
// drive from a single bot loop.
type Strategy interface {
	Name() string
	// Init is called once with the initial market snapshot, strategy params and
	// the bot's isolated ledger.
	Init(ctx context.Context, m Market, params map[string]any, ledger *wallet.Ledger) error
	// OnTick is called periodically with the latest market snapshot.
	OnTick(ctx context.Context, m Market) error
	// OnFill is called when one of the strategy's orders fills.
	OnFill(ctx context.Context, f Fill) error
	// State returns an opaque snapshot for reporting.
	State() any
}

// OrderEvent reports a terminal state change for an order discovered by a
// broker's fill poller.
type OrderEvent struct {
	OrderID string
	Status  exchange.OrderStatus
	Side    exchange.OrderSide
	Price   float64
	Qty     float64
	Fee     float64
}

// FillSource is an optional Broker capability: it can poll the exchange for
// terminal order events (fills and cancellations) since the last poll.
type FillSource interface {
	PollEvents(ctx context.Context) ([]OrderEvent, error)
}

// CancelHandler is an optional Strategy capability: it is notified when one of
// its orders is cancelled/expired/rejected so it can release reserved funds.
type CancelHandler interface {
	OnCancel(ctx context.Context, orderID string)
}

// Reconfigurable is an optional Strategy capability: update parameters in
// place while keeping the ledger, position and internal tick history.
type Reconfigurable interface {
	Reconfigure(ctx context.Context, params map[string]any) error
}

// TelemetryProvider is an optional Strategy capability reporting live
// strategy-specific metrics (SMAs, guard values, next triggers, etc.).
type TelemetryProvider interface {
	Telemetry() map[string]any
}

// CancelAller is an optional Strategy capability: it cancels all of its open
// orders (releasing reserved funds). The bot runtime calls it on Stop so that
// no orders are left orphaned on the exchange.
type CancelAller interface {
	CancelAll(ctx context.Context) error
}
