package exchange

import "time"

// OrderSide визначає сторону ордера: купівля або продаж
type OrderSide string

const (
	OrderSideBuy  OrderSide = "BUY"
	OrderSideSell OrderSide = "SELL"
)

// OrderType — тип ордера (наприклад, лімітний або маркет)
type OrderType string

const (
	OrderTypeLimit  OrderType = "LIMIT"
	OrderTypeMarket OrderType = "MARKET"
)

// OrderStatus — статус ордера
type OrderStatus string

const (
	OrderStatusNew             OrderStatus = "NEW"
	OrderStatusPartiallyFilled OrderStatus = "PARTIALLY_FILLED"
	OrderStatusFilled          OrderStatus = "FILLED"
	OrderStatusCanceled        OrderStatus = "CANCELED"
	OrderStatusRejected        OrderStatus = "REJECTED"
	OrderStatusExpired         OrderStatus = "EXPIRED"
)

// Order — базова структура ордера
type Order struct {
	ID             string
	Symbol         string
	Price          float64
	Quantity       float64
	Side           OrderSide
	Type           OrderType
	Status         OrderStatus
	CreatedAt      time.Time
	FilledQuantity float64
}

func (o *Order) CreateCounterOrder() Order {
	var counterSide OrderSide
	if o.Side == OrderSideBuy {
		counterSide = OrderSideSell
	} else {
		counterSide = OrderSideBuy
	}

	return Order{
		Symbol:         o.Symbol,
		Price:          o.Price,
		Quantity:       o.Quantity,
		Side:           counterSide,
		Type:           OrderTypeLimit,
		Status:         OrderStatusNew,
		CreatedAt:      time.Now(),
		FilledQuantity: 0,
	}
}

// PriceLevel — рівень ціни в сітці
type PriceLevel struct {
	Price    float64
	Quantity float64
}

// Position — поточна відкрита позиція по символу
type Position struct {
	Symbol   string
	Quantity float64
	AvgPrice float64
}

// Ticker — структура для даних поточного ринку
type Ticker struct {
	Symbol string
	Price  float64
	Time   time.Time
}

// Balance — структура для відображення балансу по активу
type Balance struct {
	Asset  string
	Free   float64
	Locked float64
}

// Kline — одна свічка (OHLCV).
type Kline struct {
	OpenTime time.Time
	Open     float64
	High     float64
	Low      float64
	Close    float64
	Volume   float64
}
