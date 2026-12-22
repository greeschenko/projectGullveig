package config

import (
	"os"
	"time"

	"gopkg.in/yaml.v2"
)

// Default daemon listen/connect addresses. A non-standard port is used so the
// control panel does not collide with other local services on :8080.
const (
	DefaultDaemonAddr = ":18090"
	DefaultDaemonURL  = "http://localhost:18090"
)

// Config structure for reading YAML settings
type Config struct {
	Mode      string `yaml:"mode"`
	LogFile   string `yaml:"logFile"`
	LogFormat string `yaml:"logFormat"`
	API       struct {
		Live struct {
			Key      string `yaml:"key"`
			Secret   string `yaml:"secret"`
			Endpoint string `yaml:"endpoint"`
		} `yaml:"live"`
		Testnet struct {
			Key      string `yaml:"key"`
			Secret   string `yaml:"secret"`
			Endpoint string `yaml:"endpoint"`
		} `yaml:"testnet"`
	} `yaml:"api"`
	State struct {
		OrdersFile string `yaml:"ordersFile"`
		PnlFile    string `yaml:"pnlFile"`
		DBFile     string `yaml:"dbFile"`
	} `yaml:"state"`
	Risk struct {
		MaxBots              int     `yaml:"maxBots"`
		MaxPerBotBudget      float64 `yaml:"maxPerBotBudget"`
		MaxTotalBudgetPct    float64 `yaml:"maxTotalBudgetPct"`
		MaxPairExposure      float64 `yaml:"maxPairExposure"`
		GlobalMaxDrawdownPct float64 `yaml:"globalMaxDrawdownPct"`
		LargeFeeUSD          float64 `yaml:"largeFeeUsd"`
	} `yaml:"risk"`
	Symbols []string `yaml:"symbols"`
	Trading struct {
		Pair                     string  `yaml:"pair"`
		PriceRange               float64 `yaml:"priceRange"`
		GridSize                 int     `yaml:"gridSize"`
		TradeAmount              float64 `yaml:"tradeAmount"`
		MaxLoss                  float64 `yaml:"maxLoss"`
		MaxLossPct               float64 `yaml:"maxLossPct"`
		MaxShifts                int     `yaml:"maxShifts"`
		PauseDuration            string  `yaml:"pauseDuration"`
		PriceChangeThreshold     float64 `yaml:"priceChangeThreshold"`
		ShiftThresholdMultiplier float64 `yaml:"shiftThresholdMultiplier"`
		TickInterval             string  `yaml:"tickInterval"`
		MinShiftInterval         string  `yaml:"minShiftInterval"`
		FeeRate                  float64 `yaml:"feeRate"`
	} `yaml:"trading"`
}

// Default filenames/intervals used when the config leaves them empty.
const (
	defaultOrdersFile       = "orders_state.json"
	defaultPnlFile          = "pnl_state.json"
	defaultTickInterval     = 15 * time.Second
	defaultMinShiftInterval = 60 * time.Second
)

// OrdersStateFile returns the configured orders state path or the default.
func (c *Config) OrdersStateFile() string {
	if c.State.OrdersFile != "" {
		return c.State.OrdersFile
	}
	return defaultOrdersFile
}

// PnlStateFile returns the configured PnL state path or the default.
func (c *Config) PnlStateFile() string {
	if c.State.PnlFile != "" {
		return c.State.PnlFile
	}
	return defaultPnlFile
}

// DBFile returns the configured SQLite path or the default.
func (c *Config) DBFile() string {
	if c.State.DBFile != "" {
		return c.State.DBFile
	}
	return "gullveig.db"
}

// TradableSymbols returns the configured symbol whitelist, falling back to the
// configured trading pair.
func (c *Config) TradableSymbols() []string {
	if len(c.Symbols) > 0 {
		return c.Symbols
	}
	return []string{c.Trading.Pair}
}

// RiskSettings returns global risk limits with sane defaults:
// maxBots=10, maxTotalBudgetPct=0.9, others unlimited (0).
func (c *Config) RiskSettings() (maxBots int, maxPerBotBudget, maxTotalBudgetPct, maxPairExposure, globalMaxDrawdownPct float64) {
	maxBots = c.Risk.MaxBots
	if maxBots <= 0 {
		maxBots = 10
	}
	maxPerBotBudget = c.Risk.MaxPerBotBudget
	maxTotalBudgetPct = c.Risk.MaxTotalBudgetPct
	if maxTotalBudgetPct <= 0 {
		maxTotalBudgetPct = 0.9
	}
	maxPairExposure = c.Risk.MaxPairExposure
	globalMaxDrawdownPct = c.Risk.GlobalMaxDrawdownPct
	return
}

// Tick returns the polling interval, falling back to the default on parse error.
func (c *Config) Tick() time.Duration {
	return parseDurationOr(c.Trading.TickInterval, defaultTickInterval)
}

// FeeRate returns the per-side fee fraction (default 0.001).
func (c *Config) FeeRate() float64 {
	if c.Trading.FeeRate > 0 {
		return c.Trading.FeeRate
	}
	return 0.001
}

// MinShiftCooldown returns the minimum interval between shifts.
func (c *Config) MinShiftCooldown() time.Duration {
	return parseDurationOr(c.Trading.MinShiftInterval, defaultMinShiftInterval)
}

// PauseDurationParsed returns the parsed pause duration (default 15m).
func (c *Config) PauseDurationParsed() time.Duration {
	return parseDurationOr(c.Trading.PauseDuration, 15*time.Minute)
}

func parseDurationOr(s string, fallback time.Duration) time.Duration {
	if s == "" {
		return fallback
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fallback
	}
	return d
}

// LoadConfig loads configuration from a file
func LoadConfig(filename string) (*Config, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	// Safe risk defaults apply when the risk section/fields are omitted from
	// YAML; an explicit 0 in YAML still overrides and disables that limit.
	config := Config{}
	config.Risk.MaxBots = 10
	config.Risk.MaxPerBotBudget = 500
	config.Risk.MaxTotalBudgetPct = 0.9
	config.Risk.MaxPairExposure = 500
	config.Risk.GlobalMaxDrawdownPct = 15
	err = yaml.Unmarshal(data, &config)
	if err != nil {
		return nil, err
	}

	return &config, nil
}
