package main

import (
	"testing"
	"time"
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
