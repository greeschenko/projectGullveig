package watch

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// LogEntry is one structured watcher/scheduler event. Condition progress is
// logged on state changes (not every tick) so the log stays readable and
// bounded while preserving snapshots/reasons needed to debug decisions.
type LogEntry struct {
	Time     time.Time      `json:"time"`
	Actor    string         `json:"actor"`
	Event    string         `json:"event"`
	Level    string         `json:"level,omitempty"`
	PlanID   string         `json:"planId,omitempty"`
	Symbol   string         `json:"symbol,omitempty"`
	Status   string         `json:"status,omitempty"`
	Detail   string         `json:"detail,omitempty"`
	Snapshot *Snapshot      `json:"snapshot,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

func cloneLogEntry(e LogEntry) LogEntry {
	out := e
	if e.Snapshot != nil {
		cp := *e.Snapshot
		out.Snapshot = &cp
	}
	if e.Data != nil {
		out.Data = make(map[string]any, len(e.Data))
		for k, v := range e.Data {
			out.Data[k] = v
		}
	}
	return out
}

// Log is a bounded, optionally persisted structured event log shared by the
// watcher and review scheduler.
type Log struct {
	mu      sync.Mutex
	entries []LogEntry
	cap     int
	saver   func([]LogEntry) error
	now     func() time.Time
}

// NewLog creates a bounded log (default 500 entries).
func NewLog(capacity int) *Log {
	if capacity <= 0 {
		capacity = 500
	}
	return &Log{cap: capacity, now: time.Now}
}

func (l *Log) SetSaver(fn func([]LogEntry) error) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.saver = fn
}

func (l *Log) SetNow(now func() time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if now != nil {
		l.now = now
	}
}

// Add appends one entry (newest last internally) and persists a bounded copy.
func (l *Log) Add(e LogEntry) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if e.Time.IsZero() {
		e.Time = l.now().UTC()
	}
	l.entries = append(l.entries, cloneLogEntry(e))
	if len(l.entries) > l.cap {
		l.entries = append([]LogEntry(nil), l.entries[len(l.entries)-l.cap:]...)
	}
	snapshot := make([]LogEntry, len(l.entries))
	for i, entry := range l.entries {
		snapshot[i] = cloneLogEntry(entry)
	}
	saver := l.saver
	l.mu.Unlock()
	if saver != nil {
		_ = saver(snapshot)
	}
}

// Entries returns recent entries newest first, optionally filtered by plan id
// and/or event prefix.
func (l *Log) Entries(limit int, planID, eventPrefix string) []LogEntry {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 || limit > len(l.entries) {
		limit = len(l.entries)
	}
	planID = strings.TrimSpace(planID)
	eventPrefix = strings.TrimSpace(eventPrefix)
	out := make([]LogEntry, 0, limit)
	for i := len(l.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := l.entries[i]
		if planID != "" && e.PlanID != planID {
			continue
		}
		if eventPrefix != "" && !strings.HasPrefix(e.Event, eventPrefix) {
			continue
		}
		out = append(out, cloneLogEntry(e))
	}
	return out
}

// LoadJSON restores a persisted log array.
func (l *Log) LoadJSON(raw string) error {
	if l == nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var entries []LogEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return err
	}
	if len(entries) > l.cap {
		entries = entries[len(entries)-l.cap:]
	}
	l.mu.Lock()
	l.entries = entries
	l.mu.Unlock()
	return nil
}
