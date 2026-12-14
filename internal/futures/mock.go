package futures

import (
	"context"
	"fmt"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
)

// MockOrder is a recorded order placed on the mock broker.
type MockOrder struct {
	Symbol     string
	Side       exchange.OrderSide
	Qty        float64
	ReduceOnly bool
}

// MockBroker is an in-memory Broker for tests and dry runs.
type MockBroker struct {
	mu        sync.Mutex
	series    map[string][]exchange.Kline
	positions map[string]float64
	orders    []MockOrder
	seq       int
}

func NewMockBroker() *MockBroker {
	return &MockBroker{
		series:    make(map[string][]exchange.Kline),
		positions: make(map[string]float64),
	}
}

func (m *MockBroker) SetKlines(symbol string, ks []exchange.Kline) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.series[symbol] = ks
}

func (m *MockBroker) Klines(_ context.Context, symbol, _ string, limit int) ([]exchange.Kline, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ks := m.series[symbol]
	if limit > 0 && len(ks) > limit {
		ks = ks[len(ks)-limit:]
	}
	out := make([]exchange.Kline, len(ks))
	copy(out, ks)
	return out, nil
}

func (m *MockBroker) PlaceMarket(_ context.Context, symbol string, side exchange.OrderSide, qty float64, reduceOnly bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if qty <= 0 {
		return "", fmt.Errorf("non-positive qty")
	}
	m.seq++
	m.orders = append(m.orders, MockOrder{Symbol: symbol, Side: side, Qty: qty, ReduceOnly: reduceOnly})
	if side == exchange.OrderSideBuy {
		m.positions[symbol] += qty
	} else {
		m.positions[symbol] -= qty
	}
	return fmt.Sprintf("mock-%d", m.seq), nil
}

func (m *MockBroker) Position(_ context.Context, symbol string) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.positions[symbol], nil
}

func (m *MockBroker) Orders() []MockOrder {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MockOrder, len(m.orders))
	copy(out, m.orders)
	return out
}
