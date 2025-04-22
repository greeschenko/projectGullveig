package trader

import (
	"math"
)

// GridLevel представляє ціновий рівень сітки
type GridLevel struct {
	Price     float64
	Direction string // "buy" або "sell"
}

func GenerateGridLevels(centerPrice float64, priceRange float64, gridSize int) []GridLevel {
	var levels []GridLevel
	step := priceRange / float64(gridSize)

	for i := -gridSize / 2; i <= gridSize/2; i++ {
		shiftedIndex := i
		price := centerPrice + (float64(shiftedIndex) * step)

		direction := "BUY"
		if shiftedIndex > 0 {
			direction = "SELL"
		}

		levels = append(levels, GridLevel{
			Price:     price,
			Direction: direction,
		})
	}
	return levels
}

// round округлює до 2 знаків після коми
func round(val float64) float64 {
	return math.Round(val*100) / 100
}
