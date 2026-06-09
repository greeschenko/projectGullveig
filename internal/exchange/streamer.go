package exchange

import "context"

type OrderUpdate struct {
	OrderID       string
	Symbol        string
	Side          OrderSide
	Type          OrderType
	Status        OrderStatus
	Price         float64
	Quantity      float64
	FilledQuantity float64
	IsTrade       bool
	TradeID       int64
}

type Streamer interface {
	StreamTicker(ctx context.Context, symbol string) (<-chan Ticker, <-chan error, error)
	StreamUserData(ctx context.Context) (<-chan OrderUpdate, <-chan error, error)
	Close() error
}
