package risk

import "testing"

func TestDrawdownExceeded(t *testing.T) {
	c := NewChecker(20, 3, 3, 100, 0.01)
	// profit(100) > maxProfit(50): no drawdown
	if c.DrawdownExceeded(100, 50) {
		t.Error("DrawdownExceeded should be false when profit > maxProfit")
	}
	// drawdown = 100-50 = 50 > maxLoss=20
	if !c.DrawdownExceeded(50, 100) {
		t.Error("DrawdownExceeded should be true when drawdown 50 > maxLoss 20")
	}
	// No drawdown when profit == maxProfit
	if c.DrawdownExceeded(100, 100) {
		t.Error("DrawdownExceeded should be false when profit == maxProfit")
	}
	c2 := NewChecker(0, 3, 3, 100, 0.01)
	if c2.DrawdownExceeded(50, 100) {
		t.Error("DrawdownExceeded should be false when maxLoss = 0 (disabled)")
	}
}

func TestShiftsRemaining(t *testing.T) {
	c := NewChecker(20, 3, 3, 100, 0.01)
	if !c.ShiftsRemaining(0) {
		t.Error("ShiftsRemaining should be true for shiftCount 0")
	}
	if !c.ShiftsRemaining(2) {
		t.Error("ShiftsRemaining should be true for shiftCount 2")
	}
	if c.ShiftsRemaining(3) {
		t.Error("ShiftsRemaining should be false for shiftCount 3")
	}
	if c.ShiftsRemaining(4) {
		t.Error("ShiftsRemaining should be false for shiftCount 4")
	}
}

func TestShouldShiftGrid(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	if c.ShouldShiftGrid(2000, 1700) {
		t.Error("ShouldShiftGrid should be false: diff 300 <= threshold 300")
	}
	if !c.ShouldShiftGrid(2000, 1699) {
		t.Error("ShouldShiftGrid should be true: diff 301 > threshold 300")
	}
	if c.ShouldShiftGrid(2000, 2000) {
		t.Error("ShouldShiftGrid should be false for same price")
	}
}

func TestSignificantPriceMovement(t *testing.T) {
	c := NewChecker(20, 3, 3, 100, 0.01)
	if c.SignificantPriceMovement(2000, 0) {
		t.Error("SignificantPriceMovement should be false when lastPausePrice = 0")
	}
	if !c.SignificantPriceMovement(2025, 2000) {
		t.Errorf("SignificantPriceMovement should be true: change 1.25%% > 1%% threshold")
	}
	if c.SignificantPriceMovement(2005, 2000) {
		t.Errorf("SignificantPriceMovement should be false: change 0.25%% < 1%% threshold")
	}
}
