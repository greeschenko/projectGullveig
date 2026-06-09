package bot

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adshao/go-binance/v2"
)

type Order struct {
	ID     int64
	Price  float64
	Amount float64
	Type   string
}

type GridTrader struct {
	client          *binance.Client
	tradingPair     string
	baseAsset       string
	quoteAsset      string
	priceRange      float64
	gridSize        int
	orderAmount     float64
	takeProfit      float64
	stopLoss        float64
	maxLoss         float64
	totalProfit     float64
	initialBalances map[string]float64
	activeOrders    map[int64]Order
	testMode        bool
	mutex           sync.Mutex
	stopped         bool
}

func NewGridTrader(client *binance.Client, pair string, priceRange float64, gridSize int, amount, takeProfit, stopLoss, maxLoss float64, testMode bool) *GridTrader {
	base, quote := parseSymbol(pair)
	if testMode {
		client.BaseURL = "https://testnet.binance.vision"
	}
	gt := &GridTrader{
		client:          client,
		tradingPair:     pair,
		baseAsset:       base,
		quoteAsset:      quote,
		priceRange:      priceRange,
		gridSize:        gridSize,
		orderAmount:     amount,
		takeProfit:      takeProfit,
		stopLoss:        stopLoss,
		maxLoss:         maxLoss,
		totalProfit:     0,
		initialBalances: make(map[string]float64),
		activeOrders:    make(map[int64]Order),
		testMode:        testMode,
		stopped:         false,
	}
	return gt
}

func parseSymbol(pair string) (string, string) {
	symbols := []string{"BTC", "ETH", "BNB", "USDT", "BUSD", "TUSD", "FDUSD", "USDC"}
	for _, s := range symbols {
		if strings.HasSuffix(pair, s) {
			return strings.TrimSuffix(pair, s), s
		}
	}
	return pair[:len(pair)/2], pair[len(pair)/2:]
}

func (gt *GridTrader) fetchInitialBalances() {
	ctx := context.Background()
	account, err := gt.client.NewGetAccountService().Do(ctx)
	if err != nil {
		log.Printf("❌ Error fetching initial balances: %v", err)
		return
	}
	for _, b := range account.Balances {
		if b.Asset == gt.baseAsset || b.Asset == gt.quoteAsset {
			free, err := strconv.ParseFloat(b.Free, 64)
			if err == nil {
				gt.initialBalances[b.Asset] = free
				log.Printf("📥 Initial balance for %s: %f", b.Asset, free)
			}
		}
	}
}

func (gt *GridTrader) calculateProfit() float64 {
	ctx := context.Background()
	account, err := gt.client.NewGetAccountService().Do(ctx)
	if err != nil {
		log.Printf("❌ Error calculating profit: %v", err)
		return gt.totalProfit
	}

	currentBalances := make(map[string]float64)
	var currentBTC, currentUSDT float64
	for _, b := range account.Balances {
		if b.Asset == gt.baseAsset || b.Asset == gt.quoteAsset {
			free, err := strconv.ParseFloat(b.Free, 64)
			if err == nil {
				currentBalances[b.Asset] = free
				log.Printf("📊 Current balance for %s: %f", b.Asset, free)
				if b.Asset == gt.baseAsset {
					currentBTC = free
				} else if b.Asset == gt.quoteAsset {
					currentUSDT = free
				}
			} else {
				log.Printf("⚠️ Unable to parse balance for %s: %v", b.Asset, err)
			}
		}
	}

	price, err := gt.getMarketPrice()
	if err != nil {
		log.Printf("❌ Error fetching price for profit calc: %v", err)
		return gt.totalProfit
	}

	initialBTC := gt.initialBalances[gt.baseAsset]
	initialUSDT := gt.initialBalances[gt.quoteAsset]
	initialValue := initialBTC*price + initialUSDT
	currentValue := currentBTC*price + currentUSDT

	profit := currentValue - initialValue
	log.Printf("💰 Profit calculated: %f", profit)
	log.Printf("📈 Total portfolio value: %.2f USDT (initial: %.2f, current: %.2f) [BTC: %.6f, USDT: %.2f]", currentValue, initialValue, currentValue, currentBTC, currentUSDT)

	return profit
}

func (gt *GridTrader) getMarketPrice() (float64, error) {
	ctx := context.Background()
	res, err := gt.client.NewListPricesService().Symbol(gt.tradingPair).Do(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range res {
		if p.Symbol == gt.tradingPair {
			price, _ := strconv.ParseFloat(p.Price, 64)
			log.Printf("📈 Market price: %f", price)
			return price, nil
		}
	}
	return 0, fmt.Errorf("Price not found")
}

func (gt *GridTrader) placeOrder(side string, price float64) (int64, error) {
	if len(gt.activeOrders) >= gt.gridSize*2 {
		return -1, fmt.Errorf("🚫 Skipping order at %.2f: reached max active orders.", price)
	}
	ctx := context.Background()
	order, err := gt.client.NewCreateOrderService().
		Symbol(gt.tradingPair).
		Side(binance.SideType(side)).
		Type(binance.OrderTypeLimit).
		Quantity(fmt.Sprintf("%f", gt.orderAmount)).
		Price(fmt.Sprintf("%f", price)).
		TimeInForce(binance.TimeInForceTypeGTC).Do(ctx)
	if err != nil {
		log.Printf("❌ Failed to place %s order at %.2f: %v", side, price, err)
		return 0, err
	}
	orderID := order.OrderID
	total := gt.orderAmount * price
	gt.activeOrders[orderID] = Order{
		ID:     orderID,
		Price:  price,
		Amount: gt.orderAmount,
		Type:   side,
	}
	log.Printf("✅ Placed %s order: ID=%d Price=%.2f Amount=%.4f Total=%.2f %s", side, orderID, price, gt.orderAmount, total, gt.quoteAsset)
	return orderID, nil
}

func (gt *GridTrader) updateOrders() {
	gt.mutex.Lock()
	defer gt.mutex.Unlock()

	if gt.stopped {
		log.Println("🚫 Trading has been stopped. Skipping order updates.")
		return
	}

	// 🧹 Clean inactive orders
	gt.cleanInactiveOrders()

	price, err := gt.getMarketPrice()
	if err != nil {
		log.Printf("❌ Error fetching market price: %v", err)
		return
	}

	if price <= gt.stopLoss {
		log.Println("⚠️ Stop-loss triggered! Closing all positions.")
		gt.closeAllOrders()
		gt.stopped = true
		return
	}

	step := gt.priceRange / float64(gt.gridSize)
	for i := 0; i < gt.gridSize; i++ {
		buyPrice := price - step*float64(i+1)
		sellPrice := price + step*float64(i+1)

		// Avoid placing duplicate orders
		if !gt.hasOrderAtPrice("BUY", buyPrice) {
			if _, err := gt.placeOrder("BUY", buyPrice); err != nil {
				log.Printf("❌ Error placing buy order: %v", err)
			}
		}
		if !gt.hasOrderAtPrice("SELL", sellPrice) {
			if _, err := gt.placeOrder("SELL", sellPrice); err != nil {
				log.Printf("❌ Error placing sell order: %v", err)
			}
		}
	}
}

// 🧼 Removes inactive or filled orders from activeOrders
func (gt *GridTrader) cleanInactiveOrders() {
	ctx := context.Background()
	openOrders, err := gt.client.NewListOpenOrdersService().Symbol(gt.tradingPair).Do(ctx)
	if err != nil {
		log.Printf("❌ Error fetching open orders: %v", err)
		return
	}

	openOrderIDs := make(map[int64]bool)
	for _, order := range openOrders {
		openOrderIDs[order.OrderID] = true
	}

	for id := range gt.activeOrders {
		if _, exists := openOrderIDs[id]; !exists {
			log.Printf("🧹 Removing inactive order %d from memory", id)
			delete(gt.activeOrders, id)
		}
	}

	log.Printf("ACTIVE ORDERS COUNT %d", len(gt.activeOrders))
}

// 🔎 Check if an active order exists at the specified price and type
func (gt *GridTrader) hasOrderAtPrice(orderType string, price float64) bool {
	for _, order := range gt.activeOrders {
		if order.Type == orderType && almostEqual(order.Price, price) {
			return true
		}
	}
	return false
}

// ≈ Compare two float64 with tolerance
func almostEqual(a, b float64) bool {
	const epsilon = 0.01
	return abs(a-b) < epsilon
}

func abs(a float64) float64 {
	if a < 0 {
		return -a
	}
	return a
}

func (gt *GridTrader) monitorOrders() {
	for {
		time.Sleep(10 * time.Second)

		gt.totalProfit = gt.calculateProfit()
		log.Printf("📈 Total profit: %f", gt.totalProfit)

		if gt.totalProfit < -gt.maxLoss {
			log.Println("⚠️ Max loss reached, stopping trading.")
			gt.closeAllOrders()
			gt.mutex.Lock()
			gt.stopped = true
			gt.mutex.Unlock()
			return
		}
	}
}

func (gt *GridTrader) closeAllOrders() {
	log.Println("🚨 Closing all active orders due to stop-loss or max loss.")
	gt.mutex.Lock()
	defer gt.mutex.Unlock()

	ctx := context.Background()
	for orderID := range gt.activeOrders {
		_, err := gt.client.NewCancelOrderService().Symbol(gt.tradingPair).OrderID(orderID).Do(ctx)
		if err != nil {
			log.Printf("❌ Error canceling order %d: %v", orderID, err)
		} else {
			log.Printf("🛑 Order %d canceled successfully", orderID)
			delete(gt.activeOrders, orderID)
		}
	}
}

func (gt *GridTrader) Run() {
	if gt.testMode {
		log.Println("🔄 Running in testnet mode...")
	} else {
		log.Println("🚀 Running in live mode...")
	}

	gt.fetchInitialBalances()
	go gt.monitorOrders()

	for {
		gt.mutex.Lock()
		if gt.stopped {
			gt.mutex.Unlock()
			log.Println("🛑 Trading stopped. Exiting main loop.")
			break
		}
		gt.mutex.Unlock()

		gt.updateOrders()
		time.Sleep(60 * time.Second)
	}
}
