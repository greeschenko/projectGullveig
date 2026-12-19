package exec

// StrategyParamInfo describes one strategy parameter for UI/agent clients.
type StrategyParamInfo struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // number | bool
	Description string `json:"description"`
	Default     any    `json:"default,omitempty"`
}

// StrategyInfo describes a registered strategy and its parameters.
type StrategyInfo struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Params      []StrategyParamInfo `json:"params"`
}

// StrategyCatalog lists registered strategies with parameter metadata.
func StrategyCatalog() []StrategyInfo {
	return []StrategyInfo{
		{
			Name: "grid", Description: "Symmetric limit-order grid around the start price (spot).",
			Params: []StrategyParamInfo{
				{Name: "priceRange", Type: "number", Description: "Total grid width in quote currency", Default: 60.0},
				{Name: "gridSize", Type: "number", Description: "Number of grid steps", Default: 12.0},
				{Name: "tradeAmount", Type: "number", Description: "Base quantity per order", Default: 0.01},
			},
		},
		{
			Name: "grid_guarded", Description: "Grid with a causal tick-history regime guard: pauses in strong trend or high volatility and re-centers on normalization.",
			Params: []StrategyParamInfo{
				{Name: "priceRange", Type: "number", Description: "Total grid width in quote currency", Default: 60.0},
				{Name: "gridSize", Type: "number", Description: "Number of grid steps", Default: 12.0},
				{Name: "tradeAmount", Type: "number", Description: "Base quantity per order", Default: 0.01},
				{Name: "lookback", Type: "number", Description: "Ticks used for trend/volatility guard", Default: 20},
				{Name: "maxTrendPct", Type: "number", Description: "Pause when |trend| over lookback exceeds %", Default: 2.0},
				{Name: "maxVolPct", Type: "number", Description: "Pause when per-tick volatility exceeds %", Default: 0.5},
			},
		},
		{
			Name: "dca", Description: "Spot DCA + take-profit: buys fixed quote chunks on drops and sells the accumulated position at a profit target above average entry.",
			Params: []StrategyParamInfo{
				{Name: "buyQuote", Type: "number", Description: "Quote amount spent per buy", Default: 100.0},
				{Name: "dropStepPct", Type: "number", Description: "Drop % from last fill/sell before next buy", Default: 1.0},
				{Name: "takeProfitPct", Type: "number", Description: "Take-profit % above average entry", Default: 1.5},
				{Name: "buyOnInit", Type: "bool", Description: "Place first buy immediately", Default: true},
			},
		},
		{
			Name: "momentum", Description: "Spot long/flat trend following: buys when fast SMA crosses above slow SMA, sells to cash on cross-down.",
			Params: []StrategyParamInfo{
				{Name: "fastTicks", Type: "number", Description: "Fast SMA window in ticks", Default: 5},
				{Name: "slowTicks", Type: "number", Description: "Slow SMA window in ticks", Default: 20},
				{Name: "tradeQuote", Type: "number", Description: "Quote amount per entry", Default: 100.0},
				{Name: "thresholdPct", Type: "number", Description: "Crossover buffer %", Default: 0.0},
			},
		},
	}
}
