package risk

import "time"

type State int

const (
	StateNormal State = iota
	StatePaused
)

const defaultMinShiftInterval = 60 * time.Second

type Manager struct {
	checker          *Checker
	shiftCount       int
	state            State
	lastPausePrice   float64
	pauseStartTime   time.Time
	pauseDuration    time.Duration
	lastShiftTime    time.Time
	minShiftInterval time.Duration
}

func NewManager(checker *Checker, pauseDuration time.Duration) *Manager {
	return NewManagerWithCooldown(checker, pauseDuration, defaultMinShiftInterval)
}

// NewManagerWithCooldown creates a manager with a configurable minimum interval
// between grid shifts.
func NewManagerWithCooldown(checker *Checker, pauseDuration, minShiftInterval time.Duration) *Manager {
	return &Manager{
		checker:          checker,
		shiftCount:       0,
		state:            StateNormal,
		pauseDuration:    pauseDuration,
		minShiftInterval: minShiftInterval,
	}
}

func (m *Manager) RecordShift() {
	m.lastShiftTime = time.Now()
}

func (m *Manager) State() State {
	return m.state
}

func (m *Manager) ShiftCount() int {
	return m.shiftCount
}

func (m *Manager) ResetShiftCount() {
	m.shiftCount = 0
}

func (m *Manager) LastPausePrice() float64 {
	return m.lastPausePrice
}

func (m *Manager) Evaluate(currentProfit, maxProfit, currentPrice, lastGridCenter float64) Action {
	switch m.state {
	case StatePaused:
		if m.checker.SignificantPriceMovement(currentPrice, m.lastPausePrice) {
			m.state = StateNormal
			m.shiftCount = 0
			return ActionResume
		}
		return ActionWait

	case StateNormal:
		if m.checker.DrawdownExceeded(currentProfit, maxProfit) {
			if m.checker.ShiftsRemaining(m.shiftCount) {
				if time.Since(m.lastShiftTime) >= m.minShiftInterval {
					m.shiftCount++
					return ActionShift
				}
				return ActionNone
			}
			m.state = StatePaused
			m.lastPausePrice = currentPrice
			m.pauseStartTime = time.Now()
			return ActionPause
		}

		if m.checker.ShouldShiftGrid(currentPrice, lastGridCenter) {
			return ActionShift
		}

		return ActionNone
	}

	return ActionNone
}

func (m *Manager) PauseElapsed() bool {
	if m.state != StatePaused {
		return true
	}
	return time.Since(m.pauseStartTime) >= m.pauseDuration
}

type Action int

const (
	ActionNone Action = iota
	ActionShift
	ActionPause
	ActionResume
	ActionWait
)
