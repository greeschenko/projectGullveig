package trader

import (
	"context"
	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/logger"
	"greeschenko/projectGullveig/internal/order"
	"math"
	"time"
)

// GridTrader відповідальний за управління трейдингом сітки
type GridTrader struct {
	client        exchange.Client // загальний інтерфейс клієнта
	logger        *logger.Logger
	config        *config.Config
	startTime     time.Time
	orderManager  *order.Manager
}

func NewGridTrader(client exchange.Client, logger *logger.Logger, cfg *config.Config, orderManager *order.Manager) *GridTrader {
	return &GridTrader{
		client:       client,
		logger:       logger,
		config:       cfg,
		orderManager: orderManager,
	}
}

func (g *GridTrader) Start(ctx context.Context) {
	g.startTime = time.Now()

	tradingCfg := g.config.Trading
	pair := tradingCfg.Pair
	priceRange := tradingCfg.PriceRange
	gridSize := tradingCfg.GridSize

	// Отримуємо стартову ціну з API
	ticker, err := g.client.GetTicker(ctx, pair)
	if err != nil {
		g.logger.Error("Failed to fetch ticker", "pair", pair, "error", err)
		return
	}
	startPrice := ticker.Price
	if err != nil {
		g.logger.Error("Failed to get start price", "error", err)
		return
	}

	g.logger.Info("Starting Grid Trader", "pair", pair, "startPrice", startPrice, "priceRange", priceRange, "gridSize", gridSize)

	levels := GenerateGridLevels(startPrice, priceRange, gridSize)

	for _, level := range levels {
		g.logger.Info("Grid level created", "price", level.Price, "direction", level.Direction)
	}

	for _, level := range levels {
		err := g.placeOrder(ctx, level)
		if err != nil {
			g.logger.Error("Failed to place order", "price", level.Price, "direction", level.Direction, "error", err)
		}
	}

	g.logger.Info("Grid Trader has finished placing orders")
}

func (g *GridTrader) placeOrder(ctx context.Context, level GridLevel) error {
	tradingCfg := g.config.Trading
	pair := tradingCfg.Pair
	amount := tradingCfg.TradeAmount

	side := exchange.OrderSideBuy
	if level.Direction == string(exchange.OrderSideSell) {
		side = exchange.OrderSideSell
	}

	order := exchange.Order{
		Symbol:   pair,
		Side:     side,
		Type:     exchange.OrderTypeLimit,
		Price:    level.Price,
		Quantity: amount,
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

func (g *GridTrader) ShouldShiftGrid(currentPrice float64, lastGridCenter float64) bool {
	tradingCfg := g.config.Trading
	priceRange := tradingCfg.PriceRange
	multiplier := tradingCfg.ShiftThresholdMultipler
	if multiplier == 0 {
		multiplier = 3.0
	}

	priceDiff := math.Abs(currentPrice - lastGridCenter)
	threshold := multiplier * priceRange

	return priceDiff > threshold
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
