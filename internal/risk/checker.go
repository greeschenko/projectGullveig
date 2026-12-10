package risk

import "math"

type Checker struct {
	MaxLoss                  float64
	MaxShifts                int
	ShiftThresholdMultiplier float64
	PriceRange               float64
	PriceChangeThreshold     float64
}

func NewChecker(maxLoss float64, maxShifts int, shiftThresholdMultiplier, priceRange, priceChangeThreshold float64) *Checker {
	return &Checker{
		MaxLoss:                  maxLoss,
		MaxShifts:                maxShifts,
		ShiftThresholdMultiplier: shiftThresholdMultiplier,
		PriceRange:               priceRange,
		PriceChangeThreshold:     priceChangeThreshold,
	}
}

func (c *Checker) DrawdownExceeded(currentProfit, maxProfit float64) bool {
	if c.MaxLoss <= 0 {
		return false
	}
	drawdown := maxProfit - currentProfit
	return drawdown > c.MaxLoss
}

func (c *Checker) ShiftsRemaining(shiftCount int) bool {
	return shiftCount < c.MaxShifts
}

func (c *Checker) ShouldShiftGrid(currentPrice, lastGridCenter float64) bool {
	priceDiff := math.Abs(currentPrice - lastGridCenter)
	threshold := c.ShiftThresholdMultiplier * c.PriceRange
	return priceDiff > threshold
}

func (c *Checker) SignificantPriceMovement(currentPrice, lastPausePrice float64) bool {
	if lastPausePrice == 0 {
		return false
	}
	priceChange := (currentPrice - lastPausePrice) / lastPausePrice
	return math.Abs(priceChange) > c.PriceChangeThreshold
}
