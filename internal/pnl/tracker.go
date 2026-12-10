package pnl

import (
	"encoding/json"
	"os"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/utils"
)

// maxHistorySize caps the number of snapshots kept in memory and on disk so
// that persistence stays O(cap) instead of growing without bound.
const maxHistorySize = 10000

// defaultPersistInterval bounds how often history snapshots are flushed to disk.
const defaultPersistInterval = 2 * time.Second

type Snapshot struct {
	Time      time.Time
	NetWorth  float64
	Profit    float64
	Drawdown  float64
	MaxProfit float64
}

type Tracker struct {
	mu        sync.RWMutex
	history   []Snapshot
	maxProfit float64
	filePath  string

	// Write debouncing: persist at most once per interval, but always when
	// maxProfit changes (important state) or on an explicit reset.
	persistInterval time.Duration
	lastPersist     time.Time
	mustPersist     bool

	// injectable for tests
	now         func() time.Time
	persistHook func()
}

func newTrackerState() Tracker {
	return Tracker{
		history:         make([]Snapshot, 0, 1000),
		persistInterval: defaultPersistInterval,
		now:             time.Now,
	}
}

func NewTracker() *Tracker {
	t := newTrackerState()
	return &t
}

func NewTrackerWithPersistence(filePath string) (*Tracker, error) {
	t := newTrackerState()
	t.filePath = filePath
	if err := t.load(); err != nil {
		return &t, err
	}
	return &t, nil
}

func (t *Tracker) load() error {
	if t.filePath == "" {
		return nil
	}
	data, err := os.ReadFile(t.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var state struct {
		History   []Snapshot `json:"history"`
		MaxProfit float64    `json:"maxProfit"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	t.history = state.History
	if t.history == nil {
		t.history = make([]Snapshot, 0, 1000)
	}
	if len(t.history) > maxHistorySize {
		trimmed := make([]Snapshot, maxHistorySize)
		copy(trimmed, t.history[len(t.history)-maxHistorySize:])
		t.history = trimmed
	}
	t.maxProfit = state.MaxProfit
	return nil
}

func (t *Tracker) persist() {
	if t.persistHook != nil {
		t.persistHook()
	}
	if t.filePath == "" {
		return
	}
	state := struct {
		History   []Snapshot `json:"history"`
		MaxProfit float64    `json:"maxProfit"`
	}{
		History:   t.history,
		MaxProfit: t.maxProfit,
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	_ = utils.WriteFileAtomic(t.filePath, data, 0644)
}

func (t *Tracker) Record(netWorth, initialCapital float64) Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	profit := CalculateProfit(netWorth, initialCapital)
	if profit > t.maxProfit {
		t.maxProfit = profit
		t.mustPersist = true // max profit is important state; flush immediately
	}
	drawdown := CalculateDrawdown(profit, t.maxProfit)

	snap := Snapshot{
		Time:      t.now(),
		NetWorth:  netWorth,
		Profit:    profit,
		Drawdown:  drawdown,
		MaxProfit: t.maxProfit,
	}

	t.history = append(t.history, snap)
	if len(t.history) > maxHistorySize {
		trimmed := make([]Snapshot, maxHistorySize)
		copy(trimmed, t.history[len(t.history)-maxHistorySize:])
		t.history = trimmed
	}

	if now := t.now(); t.mustPersist || now.Sub(t.lastPersist) >= t.persistInterval {
		t.persist()
		t.lastPersist = now
		t.mustPersist = false
	}
	return snap
}

func (t *Tracker) MaxProfit() float64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.maxProfit
}

func (t *Tracker) ResetMaxProfit() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.maxProfit = 0
	t.persist()
}

func (t *Tracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.history = make([]Snapshot, 0, 1000)
	t.maxProfit = 0
	t.persist()
}

func (t *Tracker) History() []Snapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	result := make([]Snapshot, len(t.history))
	copy(result, t.history)
	return result
}

func (t *Tracker) Latest() (Snapshot, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.history) == 0 {
		return Snapshot{}, false
	}
	return t.history[len(t.history)-1], true
}
