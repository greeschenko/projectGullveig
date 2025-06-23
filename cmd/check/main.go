package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/adshao/go-binance/v2"
	"gopkg.in/yaml.v2"
)

type Config struct {
	Mode    string        `yaml:"mode"`
	API     APIConfig     `yaml:"api"`
	Trading TradingConfig `yaml:"trading"`
}

type APIConfig struct {
	Live    APIKeys `yaml:"live"`
	Testnet APIKeys `yaml:"testnet"`
}

type APIKeys struct {
	Key      string `yaml:"key"`
	Secret   string `yaml:"secret"`
	Endpoint string `yaml:"endpoint"`
}

type TradingConfig struct {
	Pair        string  `yaml:"pair"`
	PriceRange  float64 `yaml:"priceRange"`
	GridSize    int     `yaml:"gridSize"`
	TradeAmount float64 `yaml:"tradeAmount"`
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func getClient(cfg *Config) *binance.Client {
	var keys APIKeys
	if cfg.Mode == "live" {
		keys = cfg.API.Live
	} else {
		keys = cfg.API.Testnet
	}

	client := binance.NewClient(keys.Key, keys.Secret)
	client.BaseURL = keys.Endpoint
	return client
}

func getBalance(client *binance.Client, pair string) error {
	account, err := client.NewGetAccountService().Do(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get account info: %w", err)
	}

	// Визначення активів
	baseAsset, quoteAsset := splitPair(pair)

	fmt.Println("=== Баланс по торговій парі", pair, "===")

	assets := map[string]string{
		baseAsset:  "Немає балансу",
		quoteAsset: "Немає балансу",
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
	startTime := endTime.AddDate(0, 0, -7)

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
	closeSum := 0.0

	for _, k := range klines {
		h := parseFloat(k.High)
		l := parseFloat(k.Low)
		c := parseFloat(k.Close)

		fmt.Println(">>>", h, l, c)

		if h > high {
			high = h
		}
		if l < low {
			low = l
		}
		closeSum += c
	}

	volatility := ((high - low) / low) * 100
	avgClose := closeSum / float64(len(klines))

	fmt.Printf("📊 Волатильність за 7 днів: %.2f%% (Low: %.2f, High: %.2f, AvgClose: %.2f)\n", volatility, low, high, avgClose)

	// === Генерація рекомендацій сітки ===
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

	fmt.Println("🛠 Рекомендовані налаштування сітки:")
	fmt.Printf("pair: %s\n", pair)
	fmt.Printf("priceRange: %.2f\n", priceRange)
	fmt.Printf("gridSize: %d\n", gridSize)
	fmt.Printf("gridStep: %.4f\n", gridStep)
	fmt.Printf("tradeAmount: (залиш без змін або адаптуй вручну)\n")

	return nil
}

func parseFloat(s string) float64 {
	val, _ := strconv.ParseFloat(s, 64)
	return val
}

func splitPair(pair string) (string, string) {
	// Простий парсер: пробує розділити по відомим quoteAsset
	quoteAssets := []string{"USDT", "BUSD", "BTC", "ETH", "BNB", "TUSD"}

	for _, quote := range quoteAssets {
		if strings.HasSuffix(pair, quote) {
			return strings.TrimSuffix(pair, quote), quote
		}
	}
	return pair[:3], pair[3:] // fallback
}

func main() {
	cfg, err := loadConfig("config.yaml")
	if err != nil {
		log.Fatalf("❌ Не вдалося завантажити конфіг: %v", err)
	}

	client := getClient(cfg)

	if err := getBalance(client, cfg.Trading.Pair); err != nil {
		log.Println("Помилка при отриманні балансу:", err)
	}

	if err := calculateVolatility(client, cfg.Trading.Pair); err != nil {
		log.Println("Помилка при розрахунку волатильності:", err)
	}
}
