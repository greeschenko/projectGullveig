package exchange

import "context"

// Client - це інтерфейс для взаємодії з біржею
type Client interface {
	GetBalance(ctx context.Context, asset string) (*Balance, error)
	GetAccount(ctx context.Context) (map[string]*Balance, error)
	PlaceOrder(ctx context.Context, order Order) (*Order, error)
	GetTicker(ctx context.Context, symbol string) (*Ticker, error)
	GetOrder(context.Context, string, string) (*Order, error)
	CancelOrder(context.Context, string, string) error
	ListOpenOrders(ctx context.Context, symbol string) ([]*Order, error)
}
