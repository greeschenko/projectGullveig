package backtest

import (
	"math"
	"testing"
)

func TestRunEmptyOrShort(t *testing.T) {
	cfg := Config{PriceRange: 100, GridSize: 10, TradeAmount: 0.01}
	if r := Run(nil, cfg); r.RoundTrips != 0 {
		t.Errorf("empty series should give 0 trips, got %d", r.RoundTrips)
	}
	if r := Run([]float64{100}, cfg); r.RoundTrips != 0 {
		t.Errorf("single price should give 0 trips, got %d", r.RoundTrips)
	}
}

func TestRunInvalidConfig(t *testing.T) {
	prices := []float64{100, 110, 90, 100}
	if r := Run(prices, Config{}); r.RoundTrips != 0 {
		t.Errorf("invalid config should give 0 trips, got %d", r.RoundTrips)
	}
}

func TestRunFlatPricesNoTrips(t *testing.T) {
	prices := []float64{100, 100, 100, 100}
	r := Run(prices, Config{PriceRange: 100, GridSize: 10, TradeAmount: 0.01})
	if r.RoundTrips != 0 {
		t.Errorf("flat prices should give 0 trips, got %d", r.RoundTrips)
	}
	if r.RealizedPnL != 0 {
		t.Errorf("flat prices should give 0 PnL, got %v", r.RealizedPnL)
	}
}

func TestRunOscillationProfitableWithNoFees(t *testing.T) {
	// Start at 100, oscillate around the grid center to trigger round trips.
	prices := []float64{100, 95, 100, 105, 100, 95, 100, 105, 100}
	cfg := Config{PriceRange: 100, GridSize: 10, TradeAmount: 0.01, FeeRate: 0}
	r := Run(prices, cfg)

	if r.RoundTrips == 0 {
		t.Fatal("expected round trips on oscillation, got 0")
	}
	if r.RealizedPnL <= 0 {
		t.Errorf("expected positive PnL with zero fees, got %v", r.RealizedPnL)
	}
	// With zero fees every completed round trip is profitable.
	if r.Wins != r.RoundTrips {
		t.Errorf("expected all wins with zero fees: %d/%d", r.Wins, r.RoundTrips)
	}
	if math.Abs(r.WinRate-100) > 1e-9 {
		t.Errorf("win rate = %v, want 100", r.WinRate)
	}
}

func TestRunHighFeesMakeTripsUnprofitable(t *testing.T) {
	prices := []float64{100, 95, 100, 105, 100, 95, 100, 105, 100}
	// Fee dominates the tiny step spread.
	cfg := Config{PriceRange: 100, GridSize: 100, TradeAmount: 0.01, FeeRate: 0.5}
	r := Run(prices, cfg)
	if r.RoundTrips == 0 {
		t.Skip("no trips to evaluate")
	}
	if r.RealizedPnL >= 0 {
		t.Errorf("expected negative PnL with huge fees, got %v", r.RealizedPnL)
	}
	if r.WinRate != 0 {
		t.Errorf("expected 0 win rate with huge fees, got %v", r.WinRate)
	}
}

func TestRunAvgPerTripConsistency(t *testing.T) {
	prices := []float64{100, 90, 100, 90, 100}
	r := Run(prices, Config{PriceRange: 100, GridSize: 10, TradeAmount: 0.01, FeeRate: 0})
	if r.RoundTrips > 0 {
		want := r.RealizedPnL / float64(r.RoundTrips)
		if math.Abs(r.AvgPerTrip-want) > 1e-9 {
			t.Errorf("AvgPerTrip = %v, want %v", r.AvgPerTrip, want)
		}
	}
}
