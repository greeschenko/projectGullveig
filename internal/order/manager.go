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
		Store:  NewStore(), // Ініціалізуємо Store всередині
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
