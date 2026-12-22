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
	client  *binance.Client
	limiter *rateLimiter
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
		// Conservative token bucket: burst 30, sustained ~15 req/s.
		limiter: newRateLimiter(30, 15),
	}, nil
}

// throttle blocks until the rate limiter grants a request slot.
func (b *BinanceClient) throttle(ctx context.Context) error {
	if b.limiter == nil {
		return nil
	}
	return b.limiter.Wait(ctx)
}

func (b *BinanceClient) GetTicker(ctx context.Context, symbol string) (*Ticker, error) {
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	ticker, err := b.client.NewListPricesService().Symbol(symbol).Do(ctx)
	if err != nil {
		return nil, err
	}
	if len(ticker) == 0 {
		return nil, fmt.Errorf("no price found for symbol %s", symbol)
	}

	price, err := parseFloat(ticker[0].Price)
	if err != nil {
		return nil, fmt.Errorf("invalid ticker price for %s: %w", symbol, err)
	}

	return &Ticker{
		Symbol: symbol,
		Price:  price,
		Time:   time.Now(),
	}, nil
}

// CreateOrder створює лімітний ордер
func (b *BinanceClient) PlaceOrder(ctx context.Context, order Order) (*Order, error) {
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	svc := b.client.NewCreateOrderService().
		Symbol(order.Symbol).
		Side(binance.SideType(order.Side)).
		Type(binance.OrderType(order.Type)).
		Quantity(strconv.FormatFloat(order.Quantity, 'f', -1, 64))
	if order.Type == OrderTypeLimit {
		svc = svc.
			Price(strconv.FormatFloat(order.Price, 'f', -1, 64)).
			TimeInForce(binance.TimeInForceTypeGTC)
	}
	resp, err := svc.Do(ctx)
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
	if err := b.throttle(ctx); err != nil {
		return err
	}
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
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	resp, err := b.client.NewListOpenOrdersService().Symbol(symbol).Do(ctx)
	if err != nil {
		return nil, err
	}

	orders := make([]*Order, 0, len(resp))
	for _, o := range resp {
		price, err := parseFloat(o.Price)
		if err != nil {
			return nil, fmt.Errorf("invalid price for order %d: %w", o.OrderID, err)
		}
		qty, err := parseFloat(o.OrigQuantity)
		if err != nil {
			return nil, fmt.Errorf("invalid quantity for order %d: %w", o.OrderID, err)
		}
		orders = append(orders, &Order{
			ID:        fmt.Sprintf("%d", o.OrderID),
			Symbol:    o.Symbol,
			Price:     price,
			Quantity:  qty,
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
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	acc, err := b.client.NewGetAccountService().Do(ctx)
	if err != nil {
		return nil, err
	}

	balances := make(map[string]*Balance, len(acc.Balances))
	for _, bal := range acc.Balances {
		free, err := parseFloat(bal.Free)
		if err != nil {
			return nil, fmt.Errorf("invalid free balance for %s: %w", bal.Asset, err)
		}
		locked, err := parseFloat(bal.Locked)
		if err != nil {
			return nil, fmt.Errorf("invalid locked balance for %s: %w", bal.Asset, err)
		}
		balances[bal.Asset] = &Balance{
			Asset:  bal.Asset,
			Free:   free,
			Locked: locked,
		}
	}
	return balances, nil
}

// GetSymbolFilters завантажує торгові фільтри (tick/step/minNotional) для символу.
func (b *BinanceClient) GetSymbolFilters(ctx context.Context, symbol string) (*SymbolFilters, error) {
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	info, err := b.client.NewExchangeInfoService().Symbol(symbol).Do(ctx)
	if err != nil {
		return nil, err
	}
	if len(info.Symbols) == 0 {
		return nil, fmt.Errorf("no exchange info for symbol %s", symbol)
	}

	f := &SymbolFilters{}
	for _, filter := range info.Symbols[0].Filters {
		filterType, _ := filter["filterType"].(string)
		switch filterType {
		case "PRICE_FILTER":
			f.TickSize = filterFloat(filter["tickSize"])
		case "LOT_SIZE":
			f.StepSize = filterFloat(filter["stepSize"])
			f.MinQty = filterFloat(filter["minQty"])
			f.MaxQty = filterFloat(filter["maxQty"])
		case "MIN_NOTIONAL", "NOTIONAL":
			f.MinNotional = filterFloat(filter["minNotional"])
		}
	}
	return f, nil
}

// GetKlines повертає свічки для символу.
func (b *BinanceClient) GetKlines(ctx context.Context, symbol, interval string, limit int) ([]Kline, error) {
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
	ks, err := b.client.NewKlinesService().Symbol(symbol).Interval(interval).Limit(limit).Do(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Kline, 0, len(ks))
	for _, k := range ks {
		out = append(out, Kline{
			OpenTime: time.UnixMilli(k.OpenTime),
			Open:     filterFloat(k.Open),
			High:     filterFloat(k.High),
			Low:      filterFloat(k.Low),
			Close:    filterFloat(k.Close),
			Volume:   filterFloat(k.Volume),
		})
	}
	return out, nil
}

// GetBestBidAsk повертає найкращі bid/ask для символу.
func (b *BinanceClient) GetBestBidAsk(ctx context.Context, symbol string) (float64, float64, error) {
	if err := b.throttle(ctx); err != nil {
		return 0, 0, err
	}
	res, err := b.client.NewListBookTickersService().Symbol(symbol).Do(ctx)
	if err != nil {
		return 0, 0, err
	}
	if len(res) == 0 {
		return 0, 0, fmt.Errorf("no book ticker for %s", symbol)
	}
	return filterFloat(res[0].BidPrice), filterFloat(res[0].AskPrice), nil
}

// filterFloat конвертує значення фільтра exchangeInfo (рядок) у float64.
func filterFloat(v interface{}) float64 {
	s, ok := v.(string)
	if !ok {
		return 0
	}
	res, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return res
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

func parseFloat(s string) (float64, error) {
	return strconv.ParseFloat(s, 64)
}

// GetOrder отримує інформацію про ордер по його ID та символу
func (b *BinanceClient) GetOrder(ctx context.Context, orderID string, symbol string) (*Order, error) {
	if err := b.throttle(ctx); err != nil {
		return nil, err
	}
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

	price, err := parseFloat(resp.Price)
	if err != nil {
		return nil, fmt.Errorf("invalid price for order %d: %w", resp.OrderID, err)
	}
	qty, err := parseFloat(resp.OrigQuantity)
	if err != nil {
		return nil, fmt.Errorf("invalid quantity for order %d: %w", resp.OrderID, err)
	}

	return &Order{
		ID:        fmt.Sprintf("%d", resp.OrderID),
		Symbol:    resp.Symbol,
		Price:     price,
		Quantity:  qty,
		Side:      OrderSide(resp.Side),
		Type:      OrderType(resp.Type),
		Status:    OrderStatus(resp.Status),
		CreatedAt: time.Now(),
	}, nil
}
