package order

import (
	"context"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
)

type Manager struct {
	Store  *Store
	client exchange.Client
	log    *logger.Logger
}

func NewManager(client exchange.Client, log *logger.Logger) *Manager {
	return &Manager{
		Store:  NewStore(),
		client: client,
		log:    log,
	}
}

func NewManagerWithStore(client exchange.Client, log *logger.Logger, store *Store) *Manager {
	return &Manager{
		Store:  store,
		client: client,
		log:    log,
	}
}

func (m *Manager) SyncOrderStatuses(ctx context.Context) error {
	orders := m.Store.List()

	for _, o := range orders {
		order, err := m.client.GetOrder(ctx, o.ID, o.Symbol)
		if err != nil {
			m.log.Warn("Failed to get order", "id", o.ID, "symbol", o.Symbol, "err", err)
			continue
		}

		if order.Status != o.Status {
			m.log.Info("Updating order status", "id", o.ID, "from", o.Status, "to", order.Status)
			m.Store.UpdateStatus(o.ID, order.Status)
		}

		switch order.Status {
		case "FILLED":
			// створити зустрічний ордер
			counterOrder := o.CreateCounterOrder()
			newOrder, err := m.client.PlaceOrder(ctx, counterOrder)
			if err != nil {
				m.log.Error("Failed to place counter order", "originalID", o.ID, "err", err)
			} else {
				m.Store.Add(newOrder)
				m.log.Info("Counter order placed", "originalID", o.ID, "newID", newOrder.ID)
			}

			// видалити старий з Store, бо він завершений
			m.Store.Delete(o.ID)

		case "CANCELED", "REJECTED", "EXPIRED":
			m.log.Warn("Removing inactive order", "id", o.ID, "status", order.Status)
			m.Store.Delete(o.ID)
		}
	}

	return nil
}

// PurgeStaleOrders перевіряє всі завантажені ордери та видаляє неактивні
func (m *Manager) PurgeStaleOrders(ctx context.Context) {
	orders := m.Store.List()
	for _, o := range orders {
		_, err := m.client.GetOrder(ctx, o.ID, o.Symbol)
		if err != nil {
			m.log.Warn("Removing stale order (not found on exchange)", "id", o.ID, "price", o.Price, "side", o.Side)
			m.Store.Delete(o.ID)
		}
	}
	m.log.Info("Purged stale orders", "remaining", len(m.Store.List()))
}

// CancelAllOpenOrders скасовує всі відкриті ордери
func (m *Manager) CancelAllOpenOrders(ctx context.Context) error {
	openOrders := m.Store.List()

	for _, ord := range openOrders {
		err := m.client.CancelOrder(ctx, ord.Symbol, ord.ID)
		if err != nil {
			m.log.Error("Failed to cancel order", "id", ord.ID, "error", err)
			continue
		}

		m.log.Info("Order canceled", "id", ord.ID, "price", ord.Price, "side", ord.Side)
		m.Store.Delete(ord.ID)
	}

	return nil
}

func (m *Manager) HandleOrderUpdate(ctx context.Context, update exchange.OrderUpdate) {
	o, ok := m.Store.Get(update.OrderID)
	if !ok {
		m.log.Debug("Received update for unknown order", "id", update.OrderID)
		return
	}

	m.Store.UpdateStatus(update.OrderID, update.Status)
	m.log.Info("Order status updated via WS", "id", update.OrderID, "status", update.Status)

	switch update.Status {
	case exchange.OrderStatusFilled:
		counterOrder := o.CreateCounterOrder()
		newOrder, err := m.client.PlaceOrder(ctx, counterOrder)
		if err != nil {
			m.log.Error("Failed to place counter order from WS", "originalID", update.OrderID, "err", err)
			return
		}
		m.Store.Add(newOrder)
		m.log.Info("Counter order placed via WS", "originalID", update.OrderID, "newID", newOrder.ID)
		m.Store.Delete(update.OrderID)

	case exchange.OrderStatusCanceled, exchange.OrderStatusRejected:
		m.log.Warn("Removing order via WS", "id", update.OrderID, "status", update.Status)
		m.Store.Delete(update.OrderID)
	}
}
