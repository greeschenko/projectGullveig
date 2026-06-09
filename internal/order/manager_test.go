package order

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
)

func TestSyncOrderStatuses_FilledCounterOrderSuccess(t *testing.T) {
	mock := exchange.NewMockClient()
	log := logger.NewLogger("", "")
	store := NewStore()
	mgr := NewManagerWithStore(mock, log, store)

	ctx := context.Background()

	order := exchange.Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: exchange.OrderSideBuy, Type: exchange.OrderTypeLimit}
	created, err := mock.PlaceOrder(ctx, order)
	if err != nil {
		t.Fatal("failed to place order on mock")
	}
	store.Add(created)

	mock.FillOrder(created.ID)

	err = mgr.SyncOrderStatuses(ctx)
	if err != nil {
		t.Fatal("SyncOrderStatuses failed:", err)
	}

	_, exists := store.Get(created.ID)
	if exists {
		t.Error("filled order should be deleted after successful counter order")
	}

	remaining := store.List()
	if len(remaining) != 1 {
		t.Fatalf("expected 1 counter order in store, got %d", len(remaining))
	}
	if remaining[0].Side != exchange.OrderSideSell {
		t.Errorf("counter order should be SELL, got %s", remaining[0].Side)
	}
}

func TestSyncOrderStatuses_FilledCounterOrderRetry(t *testing.T) {
	mock := exchange.NewMockClient()
	log := logger.NewLogger("", "")
	store := NewStore()
	mgr := NewManagerWithStore(mock, log, store)

	ctx := context.Background()

	order := exchange.Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: exchange.OrderSideBuy, Type: exchange.OrderTypeLimit}
	created, err := mock.PlaceOrder(ctx, order)
	if err != nil {
		t.Fatal("failed to place order on mock")
	}
	store.Add(created)

	mock.FillOrder(created.ID)

	mock.FailNextPlaceOrder(true)

	err = mgr.SyncOrderStatuses(ctx)
	if err != nil {
		t.Fatal("SyncOrderStatuses failed:", err)
	}

	_, exists := store.Get(created.ID)
	if !exists {
		t.Error("filled order should remain in store for retry when counter order fails")
	}

	remaining := store.List()
	if len(remaining) != 1 {
		t.Fatalf("expected 1 order (original) kept for retry, got %d", len(remaining))
	}
}

func TestSyncOrderStatuses_SkipsCounterOrderWhenPaused(t *testing.T) {
	mock := exchange.NewMockClient()
	log := logger.NewLogger("", "")
	store := NewStore()
	mgr := NewManagerWithStore(mock, log, store)

	ctx := context.Background()

	order := exchange.Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: exchange.OrderSideBuy, Type: exchange.OrderTypeLimit}
	created, err := mock.PlaceOrder(ctx, order)
	if err != nil {
		t.Fatal("failed to place order on mock")
	}
	store.Add(created)

	mgr.SetPaused(true)
	mock.FillOrder(created.ID)

	err = mgr.SyncOrderStatuses(ctx)
	if err != nil {
		t.Fatal("SyncOrderStatuses failed:", err)
	}

	_, exists := store.Get(created.ID)
	if exists {
		t.Error("filled order should be deleted when paused (no retry)")
	}

	remaining := store.List()
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining orders (no counter order placed), got %d", len(remaining))
	}
}

func TestPurgeStaleOrders_RemovesFilled(t *testing.T) {
	mock := exchange.NewMockClient()
	log := logger.NewLogger("", "")
	store := NewStore()
	mgr := NewManagerWithStore(mock, log, store)

	ctx := context.Background()

	order := exchange.Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: exchange.OrderSideBuy, Type: exchange.OrderTypeLimit}
	created, err := mock.PlaceOrder(ctx, order)
	if err != nil {
		t.Fatal("failed to place order on mock")
	}
	store.Add(created)

	mock.FillOrder(created.ID)

	mgr.PurgeStaleOrders(ctx)

	_, exists := store.Get(created.ID)
	if exists {
		t.Error("filled order should be removed by PurgeStaleOrders")
	}
}

func TestPurgeStaleOrders_KeepsNew(t *testing.T) {
	mock := exchange.NewMockClient()
	log := logger.NewLogger("", "")
	store := NewStore()
	mgr := NewManagerWithStore(mock, log, store)

	ctx := context.Background()

	order := exchange.Order{Symbol: "ETHUSDT", Price: 2000, Quantity: 0.1, Side: exchange.OrderSideBuy, Type: exchange.OrderTypeLimit}
	created, err := mock.PlaceOrder(ctx, order)
	if err != nil {
		t.Fatal("failed to place order on mock")
	}
	store.Add(created)

	mgr.PurgeStaleOrders(ctx)

	_, exists := store.Get(created.ID)
	if !exists {
		t.Error("NEW order should NOT be removed by PurgeStaleOrders")
	}
}
