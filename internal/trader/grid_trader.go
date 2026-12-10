package trader

import (
	"context"
	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/order"
	"time"
)

// GridTrader відповідальний за управління трейдингом сітки
type GridTrader struct {
	client       exchange.Client // загальний інтерфейс клієнта
	logger       *logger.Logger
	config       *config.Config
	startTime    time.Time
	orderManager *order.Manager
	filters      exchange.SymbolFilters
}

func NewGridTrader(client exchange.Client, logger *logger.Logger, cfg *config.Config, orderManager *order.Manager) *GridTrader {
	return &GridTrader{
		client:       client,
		logger:       logger,
		config:       cfg,
		orderManager: orderManager,
	}
}

func (g *GridTrader) Start(ctx context.Context) error {
	g.startTime = time.Now()

	tradingCfg := g.config.Trading
	pair := tradingCfg.Pair
	priceRange := tradingCfg.PriceRange
	gridSize := tradingCfg.GridSize

	// Отримуємо стартову ціну з API
	ticker, err := g.client.GetTicker(ctx, pair)
	if err != nil {
		g.logger.Error("Failed to fetch ticker", "pair", pair, "error", err)
		return err
	}
	startPrice := ticker.Price

	// Завантажуємо фільтри біржі (tick/step/minNotional) для коректного округлення.
	if filters, err := g.client.GetSymbolFilters(ctx, pair); err != nil {
		g.logger.Warn("Failed to load symbol filters, placing unrounded orders", "error", err)
	} else {
		g.filters = *filters
	}

	g.logger.Info("Starting Grid Trader", "pair", pair, "startPrice", startPrice, "priceRange", priceRange, "gridSize", gridSize)

	levels := GenerateGridLevels(startPrice, priceRange, gridSize)

	for _, level := range levels {
		g.logger.Info("Grid level created", "price", level.Price, "direction", level.Direction)
	}

	for _, level := range levels {
		if err := g.placeOrder(ctx, level); err != nil {
			g.logger.Error("Failed to place order", "price", level.Price, "direction", level.Direction, "error", err)
		}
	}

	g.logger.Info("Grid Trader has finished placing orders")
	return nil
}

func (g *GridTrader) placeOrder(ctx context.Context, level GridLevel) error {
	tradingCfg := g.config.Trading
	pair := tradingCfg.Pair

	price := g.filters.RoundPrice(level.Price)
	quantity := g.filters.RoundQuantity(tradingCfg.TradeAmount)

	if quantity <= 0 {
		g.logger.Warn("Skipping order: quantity rounds to zero", "levelPrice", level.Price, "amount", tradingCfg.TradeAmount)
		return nil
	}
	if !g.filters.NotionalOK(price, quantity) {
		g.logger.Warn("Skipping order: below minimum notional", "price", price, "quantity", quantity, "minNotional", g.filters.MinNotional)
		return nil
	}

	side := exchange.OrderSideBuy
	if level.Direction == string(exchange.OrderSideSell) {
		side = exchange.OrderSideSell
	}

	order := exchange.Order{
		Symbol:   pair,
		Side:     side,
		Type:     exchange.OrderTypeLimit,
		Price:    price,
		Quantity: quantity,
	}

	createdOrder, err := g.client.PlaceOrder(ctx, order)
	if err != nil {
		return err
	}

	g.logger.Info("Order placed", "id", createdOrder.ID, "price", createdOrder.Price, "quantity", createdOrder.Quantity, "side", createdOrder.Side)

	// Зберігаємо ордер у менеджер
	g.orderManager.Store.Add(createdOrder)

	return nil
}

// ShiftGrid скасовує старі ордери (за бажанням) і створює нову сітку
func (g *GridTrader) ShiftGrid(ctx context.Context, newCenter float64) error {
	g.logger.Info("Shifting grid", "newCenter", newCenter)

	// За потреби — скасувати попередні ордери
	if err := g.orderManager.CancelAllOpenOrders(ctx); err != nil {
		g.logger.Error("Failed to cancel open orders before shifting grid", "error", err)
		return err
	}

	// Згенерувати нові рівні
	levels := GenerateGridLevels(newCenter, g.config.Trading.PriceRange, g.config.Trading.GridSize)

	for _, level := range levels {
		if err := g.placeOrder(ctx, level); err != nil {
			g.logger.Error("Failed to place order", "price", level.Price, "direction", level.Direction, "error", err)
		}
	}

	g.logger.Info("✅ Grid shifted successfully")
	return nil
}
