package pnl

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTrackerDebouncesWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pnl.json")
	tr, err := NewTrackerWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}

	clock := time.Unix(1000, 0)
	tr.now = func() time.Time { return clock }
	tr.lastPersist = clock
	persists := 0
	tr.persistHook = func() { persists++ }

	// First record raises maxProfit -> forced persist.
	tr.Record(2000, 1000)
	if persists != 1 {
		t.Fatalf("first record should persist, got %d persists", persists)
	}

	// Same profit within the interval -> no persist.
	tr.Record(2000, 1000)
	if persists != 1 {
		t.Fatalf("record within interval should not persist, got %d persists", persists)
	}

	// Advance past the interval -> persist again.
	clock = clock.Add(3 * time.Second)
	tr.Record(2000, 1000)
	if persists != 2 {
		t.Fatalf("record after interval should persist, got %d persists", persists)
	}
}

func TestTrackerHistoryBounded(t *testing.T) {
	tr := NewTracker()
	n := maxHistorySize + 50
	for i := 0; i < n; i++ {
		tr.Record(float64(1000+i), 1000)
	}
	h := tr.History()
	if len(h) != maxHistorySize {
		t.Fatalf("history len = %d, want cap %d", len(h), maxHistorySize)
	}
	latest, ok := tr.Latest()
	if !ok {
		t.Fatal("expected a latest snapshot")
	}
	if latest.NetWorth != float64(1000+n-1) {
		t.Fatalf("latest networth = %v, want %v", latest.NetWorth, float64(1000+n-1))
	}
}

func TestTrackerPersistenceAtomicNoTempLeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pnl_state.json")
	tr, err := NewTrackerWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}
	tr.Record(2000, 1000)

	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file must not remain, stat err = %v", err)
	}

	reloaded, err := NewTrackerWithPersistence(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.History()) != 1 {
		t.Fatalf("history not persisted, got %d snapshots", len(reloaded.History()))
	}
}

func TestTrackerRecord(t *testing.T) {
	tr := NewTracker()
	snap := tr.Record(2000, 1000)
	if snap.NetWorth != 2000 {
		t.Errorf("NetWorth = %v, want %v", snap.NetWorth, 2000)
	}
	if snap.Profit != 1000 {
		t.Errorf("Profit = %v, want %v", snap.Profit, 1000)
	}
	if snap.Drawdown != 0 {
		t.Errorf("Drawdown = %v, want 0", snap.Drawdown)
	}
	if snap.MaxProfit != 1000 {
		t.Errorf("MaxProfit = %v, want %v", snap.MaxProfit, 1000)
	}
}

func TestTrackerMaxProfit(t *testing.T) {
	tr := NewTracker()
	tr.Record(2000, 1000) // profit = 1000
	tr.Record(1500, 1000) // profit = 500
	if tr.MaxProfit() != 1000 {
		t.Errorf("MaxProfit = %v, want %v", tr.MaxProfit(), 1000)
	}
}

func TestTrackerResetMaxProfit(t *testing.T) {
	tr := NewTracker()
	tr.Record(2000, 1000)
	tr.ResetMaxProfit()
	if tr.MaxProfit() != 0 {
		t.Errorf("MaxProfit after reset = %v, want 0", tr.MaxProfit())
	}
}

func TestTrackerHistory(t *testing.T) {
	tr := NewTracker()
	tr.Record(2000, 1000)
	tr.Record(2100, 1000)
	history := tr.History()
	if len(history) != 2 {
		t.Errorf("History length = %v, want 2", len(history))
	}
}

func TestTrackerLatest(t *testing.T) {
	tr := NewTracker()
	_, ok := tr.Latest()
	if ok {
		t.Error("Expected no latest on empty tracker")
	}
	tr.Record(2000, 1000)
	snap, ok := tr.Latest()
	if !ok {
		t.Error("Expected latest on non-empty tracker")
	}
	if snap.Profit != 1000 {
		t.Errorf("Latest profit = %v, want %v", snap.Profit, 1000)
	}
}
