package strategy

import (
	"context"
	"fmt"
	"time"
)

// GridProtection holds the protective controllers for a grid strategy.
// It mirrors the legacy single-bot risk settings:
//   - MaxLoss: shift the grid when drawdown from peak profit exceeds this USDT amount (0 disables).
//   - MaxShifts: maximum shifts before pausing (0 = unlimited).
//   - PauseDuration: how long to stay paused before retrying even without a price move (0 disables).
//   - PriceChangeThreshold: relative price move from the pause price that resumes a paused grid.
//   - ShiftThresholdMultiplier: recenter when |price-center| > multiplier*priceRange.
//   - MinShiftInterval: cooldown between loss-driven shifts.
type GridProtection struct {
	MaxLoss                  float64       `json:"maxLoss"`
	MaxLossPct               float64       `json:"maxLossPct"`
	MaxShifts                int           `json:"maxShifts"`
	PauseDuration            time.Duration `json:"pauseDuration"`
	PriceChangeThreshold     float64       `json:"priceChangeThreshold"`
	ShiftThresholdMultiplier float64       `json:"shiftThresholdMultiplier"`
	MinShiftInterval         time.Duration `json:"minShiftInterval"`
}

// DefaultGridProtection matches the historical config.yaml defaults.
func DefaultGridProtection() GridProtection {
	return GridProtection{
		MaxLoss:                  300,
		MaxLossPct:               10,
		MaxShifts:                10,
		PauseDuration:            15 * time.Minute,
		PriceChangeThreshold:     0.003,
		ShiftThresholdMultiplier: 3.0,
		MinShiftInterval:         time.Minute,
	}
}

// ProtectionEvent describes a protection action taken by a strategy so the
// runtime can audit it and surface it in human activity feeds.
type ProtectionEvent struct {
	Type       string    `json:"type"`
	Time       time.Time `json:"time"`
	Reason     string    `json:"reason,omitempty"`
	Price      float64   `json:"price,omitempty"`
	Center     float64   `json:"center,omitempty"`
	PausePrice float64   `json:"pausePrice,omitempty"`
	Drawdown   float64   `json:"drawdown,omitempty"`
	MaxLoss    float64   `json:"maxLoss,omitempty"`
	ShiftsUsed int       `json:"shiftsUsed"`
	MaxShifts  int       `json:"maxShifts"`
}

// ProtectionReporter is an optional Strategy capability: it returns pending
// protection events since the last drain.
type ProtectionReporter interface {
	DrainEvents() []ProtectionEvent
}

// ProtectionController is an optional Strategy capability: it cancels current
// orders and immediately re-centers the strategy at the given price, clearing
// any pause and resetting the shift budget.
type ProtectionController interface {
	Recenter(ctx context.Context, price float64) error
}

// Detail renders a compact human-readable event detail for audit logs.
func (e ProtectionEvent) Detail() string {
	switch e.Type {
	case "grid.shifted":
		return fmt.Sprintf("price=%.4f center=%.4f reason=%s shifts=%d/%d", e.Price, e.Center, e.Reason, e.ShiftsUsed, e.MaxShifts)
	case "grid.paused":
		return fmt.Sprintf("price=%.4f reason=%s drawdown=%.2f maxLoss=%.2f shifts=%d/%d", e.Price, e.Reason, e.Drawdown, e.MaxLoss, e.ShiftsUsed, e.MaxShifts)
	case "grid.resumed":
		return fmt.Sprintf("price=%.4f center=%.4f reason=%s shifts=reset", e.Price, e.Center, e.Reason)
	case "grid.recentered":
		return fmt.Sprintf("price=%.4f center=%.4f reason=%s shifts=reset", e.Price, e.Center, e.Reason)
	case "guard.paused":
		return fmt.Sprintf("price=%.4f reason=%s", e.Price, e.Reason)
	case "guard.resumed":
		return fmt.Sprintf("price=%.4f reason=%s", e.Price, e.Reason)
	default:
		return fmt.Sprintf("price=%.4f reason=%s", e.Price, e.Reason)
	}
}

// Data returns an event payload for the event bus/UI.
func (e ProtectionEvent) Data() map[string]any {
	return map[string]any{
		"type":       e.Type,
		"reason":     e.Reason,
		"price":      e.Price,
		"center":     e.Center,
		"pausePrice": e.PausePrice,
		"drawdown":   e.Drawdown,
		"maxLoss":    e.MaxLoss,
		"shiftsUsed": e.ShiftsUsed,
		"maxShifts":  e.MaxShifts,
		"time":       e.Time,
	}
}

func shortDuration(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}
