package risk

import (
	"testing"
	"time"
)

func TestManagerNormalState(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	if m.State() != StateNormal {
		t.Error("Initial state should be normal")
	}
}

func TestManagerEvaluateDrawdownShift(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	// profit=50, maxProfit=100, drawdown=50 > maxLoss=20, shifts remaining
	action := m.Evaluate(50, 100, 2000, 2000)
	if action != ActionShift {
		t.Errorf("Expected ActionShift, got %v", action)
	}
	if m.ShiftCount() != 1 {
		t.Errorf("ShiftCount should be 1, got %d", m.ShiftCount())
	}
}

func TestManagerEvaluateDrawdownShiftCooldown(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	m.RecordShift()
	// shift was just recorded, cooldown (60s) should block another shift
	action := m.Evaluate(50, 100, 2000, 2000)
	if action != ActionNone {
		t.Errorf("Expected ActionNone (cooldown), got %v", action)
	}
	if m.ShiftCount() != 0 {
		t.Errorf("ShiftCount should still be 0, got %d", m.ShiftCount())
	}
}

func TestManagerCustomCooldownZeroAllowsShift(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManagerWithCooldown(c, time.Minute, 0)

	m.RecordShift()
	// zero cooldown means a shift is always allowed
	if action := m.Evaluate(50, 100, 2000, 2000); action != ActionShift {
		t.Errorf("Expected ActionShift with zero cooldown, got %v", action)
	}
}

func TestManagerCustomCooldownLongBlocksShift(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManagerWithCooldown(c, time.Minute, time.Hour)

	m.RecordShift()
	if action := m.Evaluate(50, 100, 2000, 2000); action != ActionNone {
		t.Errorf("Expected ActionNone with 1h cooldown, got %v", action)
	}
}

func TestManagerEvaluateDrawdownPause(t *testing.T) {
	c := NewChecker(20, 1, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	m.Evaluate(50, 100, 2000, 2000) // first shift, shiftCount=1
	action := m.Evaluate(50, 100, 2000, 2000)
	if action != ActionPause {
		t.Errorf("Expected ActionPause, got %v", action)
	}
	if m.State() != StatePaused {
		t.Error("State should be paused")
	}
}

func TestManagerEvaluateResume(t *testing.T) {
	c := NewChecker(20, 1, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	m.Evaluate(50, 100, 2000, 2000) // shift
	m.Evaluate(50, 100, 2000, 2000) // pause
	// StatePaused, price moved significantly
	action := m.Evaluate(50, 100, 2025, 2000)
	if action != ActionResume {
		t.Errorf("Expected ActionResume, got %v", action)
	}
	if m.State() != StateNormal {
		t.Error("State should be normal after resume")
	}
}

func TestManagerEvaluateGridShift(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	// Price moved > 3*100 = 300
	action := m.Evaluate(0, 0, 2000, 1600)
	if action != ActionShift {
		t.Errorf("Expected ActionShift for large price movement, got %v", action)
	}
}

func TestManagerEvaluateNone(t *testing.T) {
	c := NewChecker(20, 3, 3.0, 100, 0.01)
	m := NewManager(c, time.Minute)

	action := m.Evaluate(0, 0, 2000, 2000)
	if action != ActionNone {
		t.Errorf("Expected ActionNone, got %v", action)
	}
}

func TestPauseElapsed(t *testing.T) {
	c := NewChecker(20, 0, 3.0, 100, 0.01)
	m := NewManager(c, time.Millisecond)

	m.Evaluate(50, 100, 2000, 2000) // pause (no shifts left)
	if m.PauseElapsed() {
		t.Error("PauseElapsed should be false immediately")
	}
	time.Sleep(2 * time.Millisecond)
	if !m.PauseElapsed() {
		t.Error("PauseElapsed should be true after duration")
	}
}
