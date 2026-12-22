package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	c := &Config{}
	if got := c.OrdersStateFile(); got != "orders_state.json" {
		t.Errorf("OrdersStateFile = %q, want default", got)
	}
	if got := c.PnlStateFile(); got != "pnl_state.json" {
		t.Errorf("PnlStateFile = %q, want default", got)
	}
	if got := c.Tick(); got != 15*time.Second {
		t.Errorf("Tick = %v, want 15s", got)
	}
	if got := c.MinShiftCooldown(); got != 60*time.Second {
		t.Errorf("MinShiftCooldown = %v, want 60s", got)
	}
	if got := c.PauseDurationParsed(); got != 15*time.Minute {
		t.Errorf("PauseDurationParsed = %v, want 15m", got)
	}
}

func TestDefaultDaemonAddress(t *testing.T) {
	if DefaultDaemonAddr != ":18090" || DefaultDaemonURL != "http://localhost:18090" {
		t.Fatalf("unexpected daemon defaults: %q / %q", DefaultDaemonAddr, DefaultDaemonURL)
	}
	if DefaultDaemonAddr == ":8080" {
		t.Fatal("default daemon port must not collide with :8080")
	}
}

func TestConfigOverrides(t *testing.T) {
	c := &Config{}
	c.State.OrdersFile = "o.json"
	c.State.PnlFile = "p.json"
	c.Trading.TickInterval = "5s"
	c.Trading.MinShiftInterval = "120s"
	c.Trading.PauseDuration = "30m"

	if c.OrdersStateFile() != "o.json" {
		t.Error("OrdersStateFile override not applied")
	}
	if c.PnlStateFile() != "p.json" {
		t.Error("PnlStateFile override not applied")
	}
	if c.Tick() != 5*time.Second {
		t.Error("Tick override not applied")
	}
	if c.MinShiftCooldown() != 120*time.Second {
		t.Error("MinShiftCooldown override not applied")
	}
	if c.PauseDurationParsed() != 30*time.Minute {
		t.Error("PauseDuration override not applied")
	}
}

func TestConfigInvalidDurationFallsBack(t *testing.T) {
	c := &Config{}
	c.Trading.TickInterval = "not-a-duration"
	if got := c.Tick(); got != 15*time.Second {
		t.Errorf("Tick with invalid value = %v, want default 15s", got)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	data := []byte("mode: \"testnet\"\nlogFile: \"x.log\"\nlogFormat: \"json\"\ntrading:\n  pair: \"ETHUSDT\"\n  tickInterval: \"10s\"\n")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if c.Mode != "testnet" || c.LogFile != "x.log" || c.LogFormat != "json" {
		t.Errorf("unexpected config: %+v", c)
	}
	if c.Trading.Pair != "ETHUSDT" || c.Tick() != 10*time.Second {
		t.Errorf("unexpected trading config: %+v", c.Trading)
	}
	mb, mpb, mtp, mpe, gdd := c.RiskSettings()
	if mb != 10 || mpb != 500 || mtp != 0.9 || mpe != 500 || gdd != 15 {
		t.Errorf("safe default risk limits = %d/%v/%v/%v/%v", mb, mpb, mtp, mpe, gdd)
	}
	// Explicit zeros in YAML must still be able to disable a limit.
	explicit := filepath.Join(dir, "explicit.yaml")
	if err := os.WriteFile(explicit, []byte("risk:\n  maxPerBotBudget: 0\n  maxPairExposure: 0\n  globalMaxDrawdownPct: 0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ec, err := LoadConfig(explicit)
	if err != nil {
		t.Fatal(err)
	}
	_, epb, _, epe, egdd := ec.RiskSettings()
	if epb != 0 || epe != 0 || egdd != 0 {
		t.Errorf("explicit zeros not preserved: %v/%v/%v", epb, epe, egdd)
	}
}

func TestRiskSettings(t *testing.T) {
	c := &Config{}
	mb, mpb, mtp, mpe, gdd := c.RiskSettings()
	if mb != 10 || mpb != 0 || mtp != 0.9 || mpe != 0 || gdd != 0 {
		t.Fatalf("defaults = %d/%v/%v/%v/%v", mb, mpb, mtp, mpe, gdd)
	}
	c.Risk.MaxBots = 3
	c.Risk.MaxPerBotBudget = 500
	c.Risk.MaxTotalBudgetPct = 0.5
	c.Risk.MaxPairExposure = 400
	c.Risk.GlobalMaxDrawdownPct = 12
	mb, mpb, mtp, mpe, gdd = c.RiskSettings()
	if mb != 3 || mpb != 500 || mtp != 0.5 || mpe != 400 || gdd != 12 {
		t.Fatalf("overrides = %d/%v/%v/%v/%v", mb, mpb, mtp, mpe, gdd)
	}
}
