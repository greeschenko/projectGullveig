package order

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

func TestStorePersistenceAtomicNoTempLeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orders_state.json")
	s, err := NewStoreWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Add(&exchange.Order{ID: "1", Symbol: "ETHUSDT"})
	s.Add(&exchange.Order{ID: "2", Symbol: "ETHUSDT"})
	s.Delete("1")

	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file must not remain, stat err = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var orders []*exchange.Order
	if err := json.Unmarshal(data, &orders); err != nil {
		t.Fatalf("persisted file is not valid JSON: %v", err)
	}
	if len(orders) != 1 || orders[0].ID != "2" {
		t.Fatalf("unexpected persisted orders: %+v", orders)
	}
}

func TestStorePersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "orders_state.json")
	s, err := NewStoreWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Add(&exchange.Order{ID: "7", Symbol: "ETHUSDT", Price: 1234})

	reloaded, err := NewStoreWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}
	o, ok := reloaded.Get("7")
	if !ok {
		t.Fatal("order 7 not restored from disk")
	}
	if o.Price != 1234 {
		t.Fatalf("price = %v, want 1234", o.Price)
	}
}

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
