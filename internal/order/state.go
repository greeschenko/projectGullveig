package order

import (
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
)

type Store struct {
	mu     sync.RWMutex
	orders map[string]*exchange.Order
}

func NewStore() *Store {
	return &Store{
		orders: make(map[string]*exchange.Order),
	}
}

func (s *Store) Add(order *exchange.Order) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orders[order.ID] = order
}

func (s *Store) Get(id string) (*exchange.Order, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.orders[id]
	return o, ok
}

func (s *Store) List() []*exchange.Order {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*exchange.Order
	for _, o := range s.orders {
		result = append(result, o)
	}
	return result
}

func (s *Store) UpdateStatus(id string, status exchange.OrderStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o, ok := s.orders[id]; ok {
		o.Status = status
	}
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.orders, id)
}
