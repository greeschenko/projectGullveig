package exchange

import "context"

// Client - це інтерфейс для взаємодії з біржею
type Client interface {
	GetBalance(ctx context.Context, asset string) (*Balance, error)
	GetAccount(ctx context.Context) (map[string]*Balance, error)
	GetSymbolFilters(ctx context.Context, symbol string) (*SymbolFilters, error)
	PlaceOrder(ctx context.Context, order Order) (*Order, error)
	GetTicker(ctx context.Context, symbol string) (*Ticker, error)
	GetOrder(context.Context, string, string) (*Order, error)
	CancelOrder(context.Context, string, string) error
	ListOpenOrders(ctx context.Context, symbol string) ([]*Order, error)
	GetKlines(ctx context.Context, symbol, interval string, limit int) ([]Kline, error)
	GetBestBidAsk(ctx context.Context, symbol string) (bid, ask float64, err error)
}
