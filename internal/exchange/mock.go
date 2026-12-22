package exchange

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type MockClient struct {
	mu             sync.RWMutex
	balances       map[string]*Balance
	orders         map[string]*Order
	ticker         *Ticker
	orderSeq       int64
	placeOrderFail bool
	tickerErr      error
	klines         []Kline
}

func NewMockClient() *MockClient {
	return &MockClient{
		balances: map[string]*Balance{
			"ETH":  {Asset: "ETH", Free: 0.5, Locked: 0},
			"USDT": {Asset: "USDT", Free: 1000, Locked: 0},
		},
		orders:   make(map[string]*Order),
		ticker:   &Ticker{Symbol: "ETHUSDT", Price: 2000, Time: time.Now()},
		orderSeq: 0,
	}
}

func (m *MockClient) SetBalance(asset string, free, locked float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.balances[asset] = &Balance{Asset: asset, Free: free, Locked: locked}
}

func (m *MockClient) SetTicker(symbol string, price float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ticker = &Ticker{Symbol: symbol, Price: price, Time: time.Now()}
}

func (m *MockClient) GetBalance(_ context.Context, asset string) (*Balance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.balances[asset]
	if !ok {
		return nil, fmt.Errorf("asset %s not found", asset)
	}
	return &Balance{Asset: b.Asset, Free: b.Free, Locked: b.Locked}, nil
}

func (m *MockClient) GetTicker(_ context.Context, _ string) (*Ticker, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.tickerErr != nil {
		return nil, m.tickerErr
	}
	return &Ticker{Symbol: m.ticker.Symbol, Price: m.ticker.Price, Time: m.ticker.Time}, nil
}

func (m *MockClient) GetAccount(_ context.Context) (map[string]*Balance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]*Balance, len(m.balances))
	for asset, b := range m.balances {
		out[asset] = &Balance{Asset: b.Asset, Free: b.Free, Locked: b.Locked}
	}
	return out, nil
}

func (m *MockClient) SetTickerError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickerErr = err
}

func (m *MockClient) GetBestBidAsk(_ context.Context, _ string) (float64, float64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p := m.ticker.Price
	return p * 0.9995, p * 1.0005, nil
}

// SetKlines sets the series returned by GetKlines (for tests).
func (m *MockClient) SetKlines(klines []Kline) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.klines = klines
}

// GetKlines returns the configured series, or a flat synthetic one at the
// current ticker price if none was set.
func (m *MockClient) GetKlines(_ context.Context, _ string, _ string, limit int) ([]Kline, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.klines) > 0 {
		out := make([]Kline, len(m.klines))
		copy(out, m.klines)
		if limit > 0 && len(out) > limit {
			out = out[len(out)-limit:]
		}
		return out, nil
	}
	n := limit
	if n <= 0 {
		n = 100
	}
	base := m.ticker.Price
	now := time.Now()
	out := make([]Kline, n)
	for i := 0; i < n; i++ {
		out[i] = Kline{OpenTime: now.Add(time.Duration(i-n) * time.Minute), Open: base, High: base, Low: base, Close: base, Volume: 1}
	}
	return out, nil
}

// GetSymbolFilters returns simple default filters suitable for tests.
func (m *MockClient) GetSymbolFilters(_ context.Context, _ string) (*SymbolFilters, error) {
	return &SymbolFilters{TickSize: 0.01, StepSize: 0.001, MinNotional: 5}, nil
}

func (m *MockClient) PlaceOrder(_ context.Context, order Order) (*Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.placeOrderFail {
		m.placeOrderFail = false
		return nil, fmt.Errorf("mock: insufficient balance")
	}
	m.orderSeq++
	id := fmt.Sprintf("mock-%d", m.orderSeq)
	status := OrderStatusNew
	if order.Type == OrderTypeMarket {
		status = OrderStatusFilled
	}
	created := &Order{
		ID:        id,
		Symbol:    order.Symbol,
		Price:     order.Price,
		Quantity:  order.Quantity,
		Side:      order.Side,
		Type:      order.Type,
		Status:    status,
		CreatedAt: time.Now(),
	}
	m.orders[id] = created
	return created, nil
}

func (m *MockClient) CancelOrder(_ context.Context, _ string, orderID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.orders, orderID)
	return nil
}

func (m *MockClient) GetOrder(_ context.Context, orderID string, _ string) (*Order, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.orders[orderID]
	if !ok {
		return nil, fmt.Errorf("order %s not found", orderID)
	}
	return o, nil
}

func (m *MockClient) ListOpenOrders(_ context.Context, _ string) ([]*Order, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []*Order
	for _, o := range m.orders {
		if o.Status == OrderStatusNew {
			result = append(result, o)
		}
	}
	return result, nil
}

func (m *MockClient) FailNextPlaceOrder(fail bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.placeOrderFail = fail
}

func (m *MockClient) FillOrder(orderID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.orders[orderID]; ok {
		o.Status = OrderStatusFilled
		// Move locked balance to free for the appropriate asset
		if o.Side == OrderSideBuy {
			// Mock: the buy fills, so we adjust balances
		}
	}
}

// SetOrderStatus forcibly sets an order's status (for tests).
func (m *MockClient) SetOrderStatus(orderID string, status OrderStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.orders[orderID]; ok {
		o.Status = status
	}
}
