package trader

// GridLevel представляє ціновий рівень сітки
type GridLevel struct {
	Price     float64
	Direction string // "BUY" або "SELL"
}

func GenerateGridLevels(centerPrice float64, priceRange float64, gridSize int) []GridLevel {
	var levels []GridLevel
	step := priceRange / float64(gridSize)

	for i := 0; i <= gridSize; i++ {
		shiftedIndex := i - gridSize/2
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
