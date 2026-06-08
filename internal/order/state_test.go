package order

import (
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestStoreAddAndGet(t *testing.T) {
	s := NewStore()
	o := &exchange.Order{ID: "1", Symbol: "ETHUSDT", Price: 2000}
	s.Add(o)

	got, ok := s.Get("1")
	if !ok {
		t.Error("Order should exist")
	}
	if got.Price != 2000 {
		t.Errorf("Price = %v, want 2000", got.Price)
	}
}

func TestStoreGetNotFound(t *testing.T) {
	s := NewStore()
	_, ok := s.Get("nonexistent")
	if ok {
		t.Error("Should not find nonexistent order")
	}
}

func TestStoreDelete(t *testing.T) {
	s := NewStore()
	s.Add(&exchange.Order{ID: "1"})
	s.Delete("1")
	_, ok := s.Get("1")
	if ok {
		t.Error("Order should be deleted")
	}
}

func TestStoreList(t *testing.T) {
	s := NewStore()
	s.Add(&exchange.Order{ID: "1"})
	s.Add(&exchange.Order{ID: "2"})
	s.Add(&exchange.Order{ID: "3"})

	orders := s.List()
	if len(orders) != 3 {
		t.Errorf("List should return 3 orders, got %d", len(orders))
	}
}

func TestStoreUpdateStatus(t *testing.T) {
	s := NewStore()
	s.Add(&exchange.Order{ID: "1", Status: exchange.OrderStatusNew})
	s.UpdateStatus("1", exchange.OrderStatusFilled)

	o, _ := s.Get("1")
	if o.Status != exchange.OrderStatusFilled {
		t.Errorf("Status = %v, want FILLED", o.Status)
	}
}

func TestStoreUpdateStatusNonexistent(t *testing.T) {
	s := NewStore()
	s.UpdateStatus("nonexistent", exchange.OrderStatusFilled) // should not panic
}

func TestStoreConcurrency(t *testing.T) {
	s := NewStore()
	done := make(chan bool)

	go func() {
		for i := 0; i < 100; i++ {
			s.Add(&exchange.Order{ID: "1"})
			s.Get("1")
			s.List()
		}
		done <- true
	}()

	go func() {
		for i := 0; i < 100; i++ {
			s.Add(&exchange.Order{ID: "2"})
			s.Get("2")
			s.List()
		}
		done <- true
	}()

	<-done
	<-done
}
