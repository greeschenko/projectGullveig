package watch

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLogRingFiltersAndPersistenceRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	l := NewLog(3)
	l.SetNow(func() time.Time { return now })
	var saved []LogEntry
	l.SetSaver(func(entries []LogEntry) error {
		saved = append([]LogEntry(nil), entries...)
		return nil
	})
	l.Add(LogEntry{Actor: "watcher", Event: "watch.created", PlanID: "p1", Symbol: "ETHUSDT"})
	l.Add(LogEntry{Actor: "watcher", Event: "watch.conditions", PlanID: "p1", Snapshot: &Snapshot{Regime: "range", ATR: 12}})
	l.Add(LogEntry{Actor: "scheduler", Event: "review.started", PlanID: "p2"})
	l.Add(LogEntry{Actor: "watcher", Event: "watch.ready", PlanID: "p1", Snapshot: &Snapshot{Regime: "range", ATR: 12}})
	if len(saved) != 3 || saved[0].Event != "watch.conditions" || saved[2].Event != "watch.ready" {
		t.Fatalf("saved ring = %+v", saved)
	}
	if saved[0].Time != now {
		t.Fatalf("entry time = %v, want %v", saved[0].Time, now)
	}
	got := l.Entries(10, "p1", "watch.")
	if len(got) != 2 || got[0].Event != "watch.ready" || got[1].Event != "watch.conditions" || got[0].Snapshot == nil {
		t.Fatalf("filtered entries = %+v", got)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	l2 := NewLog(10)
	if err := l2.LoadJSON(string(raw)); err != nil {
		t.Fatalf("LoadJSON: %v", err)
	}
	if entries := l2.Entries(10, "", ""); len(entries) != 3 || entries[0].Event != "watch.ready" {
		t.Fatalf("loaded entries = %+v", entries)
	}
}
