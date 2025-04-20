package trader

import (
	"math"
	"sort"
)

// GridLevel представляє ціновий рівень сітки
type GridLevel struct {
	Price     float64
	Direction string // "buy" або "sell"
}

// GenerateGridLevels генерує цінові рівні сітки для заданого діапазону і розміру
func GenerateGridLevels(startPrice, priceRange float64, gridSize int) []GridLevel {
	if gridSize <= 1 {
		return []GridLevel{}
	}

	half := gridSize / 2
	step := priceRange / float64(half)

	var levels []GridLevel

	for i := 1; i <= half; i++ {
		// Buy нижче поточної ціни
		price := round(startPrice - step*float64(i))
		levels = append(levels, GridLevel{
			Price:     price,
			Direction: "BUY",
		})
	}

	// Sell вище поточної ціни
	for i := 1; i <= half; i++ {
		price := round(startPrice + step*float64(i))
		levels = append(levels, GridLevel{
			Price:     price,
			Direction: "SELL",
		})
	}

	// Впорядкувати рівні для зручності
	sort.Slice(levels, func(i, j int) bool {
		return levels[i].Price < levels[j].Price
	})

	return levels
}

// round округлює до 2 знаків після коми
func round(val float64) float64 {
	return math.Round(val*100) / 100
}
