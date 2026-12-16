package main

import (
	"path/filepath"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/news"
)

func TestIntervalDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"5m":  5 * time.Minute,
		"15m": 15 * time.Minute,
		"1h":  time.Hour,
		"4h":  4 * time.Hour,
		"1d":  24 * time.Hour,
	}
	for in, want := range cases {
		got, err := intervalDuration(in)
		if err != nil || got != want {
			t.Errorf("intervalDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "h", "0m", "5x", "abc"} {
		if _, err := intervalDuration(bad); err == nil {
			t.Errorf("intervalDuration(%q) expected error", bad)
		}
	}
}

func TestSplitSymbols(t *testing.T) {
	got := splitSymbols(" ETHUSDT, btcusdt ,, ")
	if len(got) != 2 || got[0] != "ETHUSDT" || got[1] != "BTCUSDT" {
		t.Fatalf("got %v", got)
	}
}

func TestSaveLoadStateResume(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)

	r := &runner{
		interval: "15m", symbols: []string{"ETHUSDT", "BTCUSDT"}, horizon: 4, newsHorizon: 4,
		statePath: statePath,
		states: map[string]*seriesState{
			"ETHUSDT": {symbol: "ETHUSDT", lastBarTime: now, newsLogged: true, lastNewsScore: -0.2, lastNewsLabel: news.LabelBearish,
				pending:     []forecast.Prediction{{Symbol: "ETHUSDT", BarTime: now, Horizon: 4}},
				pendingNews: []news.SnapshotPrediction{{Symbol: "ETHUSDT", BarTime: now, Horizon: 4, Score: -0.2}},
			},
			"BTCUSDT": {symbol: "BTCUSDT"},
		},
		predictions: 5, newsSnaps: 2,
		outcomes:     []forecast.Outcome{{Prediction: forecast.Prediction{Symbol: "ETHUSDT", BarTime: now}}},
		newsOutcomes: []news.SnapshotOutcome{{SnapshotPrediction: news.SnapshotPrediction{Symbol: "BTCUSDT", BarTime: now}}},
	}
	r.predictions = 5
	if err := r.saveState(); err != nil {
		t.Fatal(err)
	}

	r2 := &runner{
		interval: "15m", symbols: []string{"ETHUSDT", "BTCUSDT"}, horizon: 4, newsHorizon: 4,
		statePath: statePath,
		states:    map[string]*seriesState{"ETHUSDT": {symbol: "ETHUSDT"}, "BTCUSDT": {symbol: "BTCUSDT"}},
	}
	if err := r2.loadState(); err != nil {
		t.Fatal(err)
	}
	if !r2.resume || r2.predictions != 5 || len(r2.outcomes) != 1 || len(r2.newsOutcomes) != 1 || r2.newsSnaps != 2 {
		t.Fatalf("loaded counts wrong: resume=%v preds=%d outcomes=%d newsOut=%d newsSnaps=%d", r2.resume, r2.predictions, len(r2.outcomes), len(r2.newsOutcomes), r2.newsSnaps)
	}
	st := r2.states["ETHUSDT"]
	if len(st.pending) != 1 || len(st.pendingNews) != 1 || !st.newsLogged || st.lastNewsLabel != news.LabelBearish || st.lastNewsScore != -0.2 {
		t.Fatalf("loaded series state wrong: %+v", st)
	}
	if !st.lastBarTime.Equal(now) {
		t.Fatalf("lastBarTime = %v, want %v", st.lastBarTime, now)
	}

	// Config mismatch must fail loudly rather than corrupting the state.
	r3 := &runner{
		interval: "1h", symbols: []string{"ETHUSDT", "BTCUSDT"}, horizon: 4, newsHorizon: 4,
		statePath: statePath, states: map[string]*seriesState{"ETHUSDT": {}, "BTCUSDT": {}},
	}
	if err := r3.loadState(); err == nil {
		t.Fatal("expected config mismatch error")
	}
}
