package trader

import (
	"testing"
)

func TestGenerateGridLevelsCount(t *testing.T) {
	levels := GenerateGridLevels(2000, 100, 10)
	// gridSize + 1 levels (10 + 1 = 11)
	if len(levels) != 11 {
		t.Errorf("Expected 11 levels, got %d", len(levels))
	}

	levels = GenerateGridLevels(2000, 100, 5)
	if len(levels) != 6 {
		t.Errorf("Expected 6 levels, got %d", len(levels))
	}
}

func TestGenerateGridLevelsSymmetry(t *testing.T) {
	levels := GenerateGridLevels(2000, 100, 10)
	// Check symmetrical around center
	for i, l := range levels {
		expectedPrice := 2000 + float64(i-5)*(100.0/10)
		if l.Price != expectedPrice {
			t.Errorf("Level %d: expected price %.2f, got %.2f", i, expectedPrice, l.Price)
		}
	}
}

func TestGenerateGridLevelsDirection(t *testing.T) {
	levels := GenerateGridLevels(2000, 100, 10)
	for i, l := range levels {
		if i < 5 {
			if l.Direction != "BUY" {
				t.Errorf("Level %d (below center): expected BUY, got %s", i, l.Direction)
			}
		} else if i > 5 {
			if l.Direction != "SELL" {
				t.Errorf("Level %d (above center): expected SELL, got %s", i, l.Direction)
			}
		} else {
			// Center level (i=5) is BUY
			if l.Direction != "BUY" {
				t.Errorf("Level %d (center): expected BUY, got %s", i, l.Direction)
			}
		}
	}
}

func TestGenerateGridLevelsStep(t *testing.T) {
	// With priceRange=50 and gridSize=5, step should be 10
	levels := GenerateGridLevels(2000, 50, 5)
	for i := 1; i < len(levels); i++ {
		diff := levels[i].Price - levels[i-1].Price
		if diff != 10 {
			t.Errorf("Step between level %d and %d should be 10, got %.2f", i-1, i, diff)
		}
	}
}

func TestGenerateGridLevelsCenterPrice(t *testing.T) {
	// Center level should equal centerPrice
	levels := GenerateGridLevels(2000, 100, 10)
	centerIdx := 5 // gridSize/2
	if levels[centerIdx].Price != 2000 {
		t.Errorf("Center level price = %.2f, want 2000", levels[centerIdx].Price)
	}
}
