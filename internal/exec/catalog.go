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
				{Name: "maxLoss", Type: "number", Description: "Shift the grid when drawdown from peak profit exceeds this USDT amount (used when maxLossPct is 0)", Default: 300.0},
				{Name: "maxLossPct", Type: "number", Description: "Shift when drawdown exceeds this % of the bot's starting value (0 disables; default 10)", Default: 10.0},
				{Name: "maxShifts", Type: "number", Description: "Maximum grid shifts before pausing (0 = unlimited)", Default: 10},
				{Name: "pauseDuration", Type: "number", Description: "Pause duration in seconds before retrying without a price move", Default: 900},
				{Name: "priceChangeThreshold", Type: "number", Description: "Relative price move from pause price that resumes trading (0.003 = 0.3%)", Default: 0.003},
				{Name: "shiftThresholdMultiplier", Type: "number", Description: "Recenter when price leaves center by this multiple of priceRange", Default: 3.0},
				{Name: "minShiftInterval", Type: "number", Description: "Minimum seconds between loss-driven shifts", Default: 60},
			},
		},
		{
			Name: "grid_guarded", Description: "Grid with a causal tick-history regime guard: pauses in strong trend or high volatility and re-centers on normalization.",
			Params: []StrategyParamInfo{
				{Name: "priceRange", Type: "number", Description: "Total grid width in quote currency", Default: 60.0},
				{Name: "gridSize", Type: "number", Description: "Number of grid steps", Default: 12.0},
				{Name: "tradeAmount", Type: "number", Description: "Base quantity per order", Default: 0.01},
				{Name: "maxLoss", Type: "number", Description: "Shift the grid when drawdown from peak profit exceeds this USDT amount (used when maxLossPct is 0)", Default: 300.0},
				{Name: "maxLossPct", Type: "number", Description: "Shift when drawdown exceeds this % of the bot's starting value (0 disables; default 10)", Default: 10.0},
				{Name: "maxShifts", Type: "number", Description: "Maximum grid shifts before pausing (0 = unlimited)", Default: 10},
				{Name: "pauseDuration", Type: "number", Description: "Pause duration in seconds before retrying without a price move", Default: 900},
				{Name: "priceChangeThreshold", Type: "number", Description: "Relative price move from pause price that resumes trading (0.003 = 0.3%)", Default: 0.003},
				{Name: "shiftThresholdMultiplier", Type: "number", Description: "Recenter when price leaves center by this multiple of priceRange", Default: 3.0},
				{Name: "minShiftInterval", Type: "number", Description: "Minimum seconds between loss-driven shifts", Default: 60},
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
