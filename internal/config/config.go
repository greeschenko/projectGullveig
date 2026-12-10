package config

import (
	"os"

	"gopkg.in/yaml.v2"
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
	Trading struct {
		Pair                    string  `yaml:"pair"`
		PriceRange              float64 `yaml:"priceRange"`
		GridSize                int     `yaml:"gridSize"`
		TradeAmount             float64 `yaml:"tradeAmount"`
		MaxLoss                 float64 `yaml:"maxLoss"`
		MaxShifts               int     `yaml:"maxShifts"`
		PauseDuration           string  `yaml:"pauseDuration"`
		PriceChangeThreshold    float64 `yaml:"priceChangeThreshold"`
		ShiftThresholdMultipler float64 `yaml:"shiftThresholdMultiplier"`
	} `yaml:"trading"`
}

// LoadConfig loads configuration from a file
func LoadConfig(filename string) (*Config, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	var config Config
	err = yaml.Unmarshal(data, &config)
	if err != nil {
		return nil, err
	}

	return &config, nil
}
