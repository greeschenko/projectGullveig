package exchange

import "math"

// SymbolFilters holds the Binance exchange filters relevant to order placement.
// Zero values disable the corresponding rounding/validation (passthrough).
type SymbolFilters struct {
	TickSize    float64 // price must be a multiple of this
	StepSize    float64 // quantity must be a multiple of this
	MinQty      float64
	MaxQty      float64
	MinNotional float64
}

// RoundPrice rounds price to the nearest tick size.
func (f SymbolFilters) RoundPrice(price float64) float64 {
	return roundToStep(price, f.TickSize)
}

// RoundQuantity floors quantity to the step size (never rounds up, to avoid
// attempting to trade more than available).
func (f SymbolFilters) RoundQuantity(qty float64) float64 {
	return floorToStep(qty, f.StepSize)
}

// NotionalOK reports whether price*quantity satisfies the minimum notional.
func (f SymbolFilters) NotionalOK(price, qty float64) bool {
	if f.MinNotional <= 0 {
		return true
	}
	return price*qty >= f.MinNotional
}

func roundToStep(value, step float64) float64 {
	if step <= 0 {
		return value
	}
	return normalize(math.Round(value/step) * step)
}

func floorToStep(value, step float64) float64 {
	if step <= 0 {
		return value
	}
	// +epsilon guards against float division landing just below an integer
	// (e.g. 0.01/0.00001 = 999.9999... flooring to 0.00999 instead of 0.01).
	return normalize(math.Floor(value/step+1e-9) * step)
}

// normalize removes floating-point noise introduced by step multiplication.
func normalize(v float64) float64 {
	return math.Round(v*1e8) / 1e8
}
