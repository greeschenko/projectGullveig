package main

import (
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/strategy"
)

func TestGridProtectionFromConfig(t *testing.T) {
	cfg := &config.Config{}
	cfg.Trading.MaxLoss = 125
	cfg.Trading.MaxLossPct = 7.5
	cfg.Trading.MaxShifts = 4
	cfg.Trading.PauseDuration = "5m"
	cfg.Trading.PriceChangeThreshold = 0.01
	cfg.Trading.ShiftThresholdMultiplier = 2.0
	cfg.Trading.MinShiftInterval = "30s"
	got := gridProtectionFromConfig(cfg)
	if got.MaxLoss != 125 || got.MaxLossPct != 7.5 || got.MaxShifts != 4 || got.PauseDuration != 5*time.Minute ||
		got.PriceChangeThreshold != 0.01 || got.ShiftThresholdMultiplier != 2.0 || got.MinShiftInterval != 30*time.Second {
		t.Fatalf("unexpected protection from config: %+v", got)
	}
	// Missing config fields fall back to defaults.
	def := gridProtectionFromConfig(&config.Config{})
	want := strategy.DefaultGridProtection()
	if def.MaxLoss != want.MaxLoss || def.MaxLossPct != want.MaxLossPct || def.MaxShifts != want.MaxShifts ||
		def.ShiftThresholdMultiplier != want.ShiftThresholdMultiplier ||
		def.PriceChangeThreshold != want.PriceChangeThreshold ||
		def.PauseDuration != want.PauseDuration || def.MinShiftInterval != want.MinShiftInterval {
		t.Fatalf("defaults = %+v, want %+v", def, want)
	}
}
