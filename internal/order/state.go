package order

import (
	"encoding/json"
	"os"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/utils"
)

type Store struct {
	mu       sync.RWMutex
	orders   map[string]*exchange.Order
	filePath string
}

func NewStore() *Store {
	return &Store{
		orders: make(map[string]*exchange.Order),
	}
}

func NewStoreWithPersistence(filePath string) (*Store, error) {
	s := &Store{
		orders:   make(map[string]*exchange.Order),
		filePath: filePath,
	}
	if err := s.load(); err != nil {
		return s, err
	}
	return s, nil
}

func (s *Store) Add(order *exchange.Order) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orders[order.ID] = order
	s.persist()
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
	s.persist()
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.orders, id)
	s.persist()
}

func (s *Store) ClearAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orders = make(map[string]*exchange.Order)
	s.persist()
}

func (s *Store) load() error {
	if s.filePath == "" {
		return nil
	}
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var orders []*exchange.Order
	if err := json.Unmarshal(data, &orders); err != nil {
		return err
	}
	s.orders = make(map[string]*exchange.Order, len(orders))
	for _, o := range orders {
		s.orders[o.ID] = o
	}
	return nil
}

func (s *Store) persist() {
	if s.filePath == "" {
		return
	}
	orders := make([]*exchange.Order, 0, len(s.orders))
	for _, o := range s.orders {
		orders = append(orders, o)
	}
	data, err := json.MarshalIndent(orders, "", "  ")
	if err != nil {
		return
	}
	_ = utils.WriteFileAtomic(s.filePath, data, 0644)
}
