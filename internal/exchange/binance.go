package exchange

import (
	"context"
	"fmt"
	"github.com/adshao/go-binance/v2"
	"strconv"
	"time"

	"greeschenko/projectGullveig/internal/config"
)

type BinanceClient struct {
	client *binance.Client
}

// NewBinanceClient створює екземпляр клієнта Binance на основі конфігурації.
func NewBinanceClient(cfg *config.Config) (*BinanceClient, error) {
	var (
		apiKey    string
		secretKey string
		endpoint  string
	)

	switch cfg.Mode {
	case "live":
		apiKey = cfg.API.Live.Key
		secretKey = cfg.API.Live.Secret
		endpoint = cfg.API.Live.Endpoint
	case "testnet":
		apiKey = cfg.API.Testnet.Key
		secretKey = cfg.API.Testnet.Secret
		endpoint = cfg.API.Testnet.Endpoint
	default:
		return nil, fmt.Errorf("unsupported mode: %s", cfg.Mode)
	}

	client := binance.NewClient(apiKey, secretKey)

	// Для роботи з тестовим середовищем необхідно змінити базовий URL
	if endpoint != "" {
		client.BaseURL = endpoint
	}

	return &BinanceClient{
		client: client,
	}, nil
}

func (b *BinanceClient) GetTicker(ctx context.Context, symbol string) (*Ticker, error) {
	ticker, err := b.client.NewListPricesService().Symbol(symbol).Do(ctx)
	if err != nil {
		return nil, err
	}
	if len(ticker) == 0 {
		return nil, fmt.Errorf("no price found for symbol %s", symbol)
	}

	price := parseFloat(ticker[0].Price)

	return &Ticker{
		Symbol: symbol,
		Price:  price,
		Time:   time.Now(),
	}, nil
}

// CreateOrder створює лімітний ордер
func (b *BinanceClient) PlaceOrder(ctx context.Context, order Order) (*Order, error) {
	resp, err := b.client.NewCreateOrderService().
		Symbol(order.Symbol).
		Side(binance.SideType(order.Side)).
		Type(binance.OrderType(order.Type)).
		Quantity(fmt.Sprintf("%f", order.Quantity)).
		Price(fmt.Sprintf("%f", order.Price)).
		TimeInForce(binance.TimeInForceTypeGTC).
		Do(ctx)
	if err != nil {
		return nil, err
	}

	return &Order{
		ID:        fmt.Sprintf("%d", resp.OrderID),
		Symbol:    resp.Symbol,
		Price:     order.Price,
		Quantity:  order.Quantity,
		Side:      order.Side,
		Type:      order.Type,
		Status:    OrderStatusNew,
		CreatedAt: time.Now(),
	}, nil
}

// CancelOrder скасовує ордер
func (b *BinanceClient) CancelOrder(ctx context.Context, symbol string, orderID string) error {
	id, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid orderID format: %v", err)
	}

	_, err = b.client.NewCancelOrderService().
		Symbol(symbol).
		OrderID(id).
		Do(ctx)

	return err
}

func (b *BinanceClient) ListOpenOrders(ctx context.Context, symbol string) ([]*Order, error) {
	resp, err := b.client.NewListOpenOrdersService().Symbol(symbol).Do(ctx)
	if err != nil {
		return nil, err
	}

	orders := make([]*Order, 0, len(resp))
	for _, o := range resp {
		orders = append(orders, &Order{
			ID:        fmt.Sprintf("%d", o.OrderID),
			Symbol:    o.Symbol,
			Price:     parseFloat(o.Price),
			Quantity:  parseFloat(o.OrigQuantity),
			Side:      OrderSide(o.Side),
			Type:      OrderType(o.Type),
			Status:    OrderStatus(o.Status),
			CreatedAt: time.Now(),
		})
	}
	return orders, nil
}

// GetAccount повертає мапу балансів усіх активів одним запитом.
func (b *BinanceClient) GetAccount(ctx context.Context) (map[string]*Balance, error) {
	acc, err := b.client.NewGetAccountService().Do(ctx)
	if err != nil {
		return nil, err
	}

	balances := make(map[string]*Balance, len(acc.Balances))
	for _, bal := range acc.Balances {
		balances[bal.Asset] = &Balance{
			Asset:  bal.Asset,
			Free:   parseFloat(bal.Free),
			Locked: parseFloat(bal.Locked),
		}
	}
	return balances, nil
}

// GetBalance повертає баланс по активу
func (b *BinanceClient) GetBalance(ctx context.Context, asset string) (*Balance, error) {
	balances, err := b.GetAccount(ctx)
	if err != nil {
		return nil, err
	}
	if bal, ok := balances[asset]; ok {
		return bal, nil
	}
	return nil, fmt.Errorf("asset %s not found", asset)
}

func parseFloat(s string) float64 {
	res, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return -1
	}
	return res
}

// GetOrder отримує інформацію про ордер по його ID та символу
func (b *BinanceClient) GetOrder(ctx context.Context, orderID string, symbol string) (*Order, error) {
	id, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid orderID format: %w", err)
	}

	resp, err := b.client.NewGetOrderService().
		Symbol(symbol).
		OrderID(id).
		Do(ctx)
	if err != nil {
		return nil, err
	}

	return &Order{
		ID:        fmt.Sprintf("%d", resp.OrderID),
		Symbol:    resp.Symbol,
		Price:     parseFloat(resp.Price),
		Quantity:  parseFloat(resp.OrigQuantity), // переконайтеся, що у вас правильне поле для кількості
		Side:      OrderSide(resp.Side),          // використання правильного типу
		Type:      OrderType(resp.Type),          // використання правильного типу
		Status:    OrderStatus(resp.Status),      // використання правильного типу
		CreatedAt: time.Now(),
	}, nil
}
