package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/adshao/go-binance/v2"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/utils"
)

func getRawBinanceClient(cfg *config.Config) *binance.Client {
	var (
		apiKey    string
		secretKey string
		endpoint  string
	)

	switch cfg.Mode {
	case "live":
		apiKey = cfg.API.Live.Key
		secretKey = cfg.API.Live.Secret
		endpoint = cfg.API.Live.Endpoint
	default:
		apiKey = cfg.API.Testnet.Key
		secretKey = cfg.API.Testnet.Secret
		endpoint = cfg.API.Testnet.Endpoint
	}

	client := binance.NewClient(apiKey, secretKey)
	client.BaseURL = endpoint
	return client
}

func printBalance(client *binance.Client, pair string) error {
	account, err := client.NewGetAccountService().Do(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get account info: %w", err)
	}

	baseAsset, quoteAsset := utils.ParsePair(pair)

	fmt.Println("=== Balance for pair", pair, "===")

	assets := map[string]string{
		baseAsset:  "No balance",
		quoteAsset: "No balance",
	}

	for _, b := range account.Balances {
		if b.Asset == baseAsset || b.Asset == quoteAsset {
			assets[b.Asset] = fmt.Sprintf("Free=%s Locked=%s", b.Free, b.Locked)
		}
	}

	fmt.Printf("%s: %s\n", baseAsset, assets[baseAsset])
	fmt.Printf("%s: %s\n", quoteAsset, assets[quoteAsset])

	return nil
}

func calculateVolatility(client *binance.Client, pair string) error {
	endTime := time.Now()
	startTime := endTime.AddDate(0, 0, -3)

	klines, err := client.NewKlinesService().
		Symbol(pair).
		Interval("1h").
		StartTime(startTime.UnixMilli()).
		EndTime(endTime.UnixMilli()).
		Do(context.Background())

	if err != nil {
		return fmt.Errorf("failed to get historical data: %w", err)
	}

	if len(klines) == 0 {
		return fmt.Errorf("no historical data found")
	}

	high := -1.0
	low := 1e10

	for _, k := range klines {
		h, _ := strconv.ParseFloat(k.High, 64)
		l, _ := strconv.ParseFloat(k.Low, 64)

		if h > high {
			high = h
		}
		if l < low {
			low = l
		}
	}

	volatility := ((high - low) / low) * 100

	fmt.Printf("Volatility (3 days): %.2f%% (Low: %.2f, High: %.2f)\n", volatility, low, high)

	priceRange := high - low
	var gridSize int
	switch {
	case volatility < 2:
		gridSize = 5
	case volatility < 5:
		gridSize = 10
	default:
		gridSize = 20
	}
	gridStep := priceRange / float64(gridSize)

	fmt.Println("Recommended grid settings:")
	fmt.Printf("  priceRange: %.2f\n", priceRange)
	fmt.Printf("  gridSize: %d\n", gridSize)
	fmt.Printf("  gridStep: %.4f\n", gridStep)

	return nil
}

func main() {
	cfg, err := config.LoadConfig("config.yaml")
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	client := getRawBinanceClient(cfg)

	if err := printBalance(client, cfg.Trading.Pair); err != nil {
		log.Println("Balance error:", err)
	}

	ec, err := exchange.NewBinanceClient(cfg)
	if err != nil {
		log.Println("Exchange client error:", err)
	} else {
		ticker, err := ec.GetTicker(context.Background(), cfg.Trading.Pair)
		if err != nil {
			log.Println("Ticker error:", err)
		} else {
			fmt.Printf("Current price: %.2f\n", ticker.Price)
		}
	}

	if err := calculateVolatility(client, cfg.Trading.Pair); err != nil {
		log.Println("Volatility error:", err)
	}
}
