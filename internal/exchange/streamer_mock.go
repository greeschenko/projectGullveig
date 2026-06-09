package exchange

import (
	"context"
	"sync"
	"time"
)

type MockStreamer struct {
	mu          sync.RWMutex
	tickerCh    chan Ticker
	tickerErrCh chan error
	orderCh     chan OrderUpdate
	orderErrCh  chan error
	closed      bool
}

func NewMockStreamer() *MockStreamer {
	return &MockStreamer{
		tickerCh:    make(chan Ticker, 10),
		tickerErrCh: make(chan error, 10),
		orderCh:     make(chan OrderUpdate, 10),
		orderErrCh:  make(chan error, 10),
	}
}

func (m *MockStreamer) StreamTicker(_ context.Context, _ string) (<-chan Ticker, <-chan error, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, nil, nil
	}
	return m.tickerCh, m.tickerErrCh, nil
}

func (m *MockStreamer) StreamUserData(_ context.Context) (<-chan OrderUpdate, <-chan error, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, nil, nil
	}
	return m.orderCh, m.orderErrCh, nil
}

func (m *MockStreamer) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	close(m.tickerCh)
	close(m.tickerErrCh)
	close(m.orderCh)
	close(m.orderErrCh)
	return nil
}

func (m *MockStreamer) SendTicker(symbol string, price float64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return
	}
	m.tickerCh <- Ticker{
		Symbol: symbol,
		Price:  price,
		Time:   time.Now(),
	}
}

func (m *MockStreamer) SendOrderUpdate(update OrderUpdate) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return
	}
	m.orderCh <- update
}

func (m *MockStreamer) SendTickerError(err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return
	}
	m.tickerErrCh <- err
}

func (m *MockStreamer) SendOrderError(err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return
	}
	m.orderErrCh <- err
}
