package pnl

import (
	"math"
	"testing"
)

func TestCalculateNetWorth(t *testing.T) {
	tests := []struct {
		name string
		p    Portfolio
		want float64
	}{
		{
			name: "basic",
			p:    Portfolio{BaseFree: 0.5, BaseLocked: 0, QuoteFree: 1000, QuoteLocked: 0, Price: 2000},
			want: 2000,
		},
		{
			name: "with locked",
			p:    Portfolio{BaseFree: 0.3, BaseLocked: 0.2, QuoteFree: 500, QuoteLocked: 500, Price: 2000},
			want: 2000,
		},
		{
			name: "zero",
			p:    Portfolio{},
			want: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalculateNetWorth(tt.p)
			if math.Abs(got-tt.want) > 0.001 {
				t.Errorf("CalculateNetWorth() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCalculateProfit(t *testing.T) {
	got := CalculateProfit(2000, 1000)
	if got != 1000 {
		t.Errorf("CalculateProfit() = %v, want %v", got, 1000)
	}
	got = CalculateProfit(500, 1000)
	if got != -500 {
		t.Errorf("CalculateProfit() = %v, want %v", got, -500)
	}
}

func TestCalculateDrawdown(t *testing.T) {
	tests := []struct {
		profit, maxProfit, want float64
	}{
		{100, 200, 100},
		{200, 200, 0},
		{300, 200, 0},
		{0, 100, 100},
	}
	for _, tt := range tests {
		got := CalculateDrawdown(tt.profit, tt.maxProfit)
		if got != tt.want {
			t.Errorf("CalculateDrawdown(%v, %v) = %v, want %v", tt.profit, tt.maxProfit, got, tt.want)
		}
	}
}

func TestCalculateDrawdownPct(t *testing.T) {
	tests := []struct {
		drawdown, maxProfit, want float64
	}{
		{50, 100, 50},
		{0, 100, 0},
		{100, 100, 100},
		{50, 0, 0},
	}
	for _, tt := range tests {
		got := CalculateDrawdownPct(tt.drawdown, tt.maxProfit)
		if math.Abs(got-tt.want) > 0.001 {
			t.Errorf("CalculateDrawdownPct(%v, %v) = %v, want %v", tt.drawdown, tt.maxProfit, got, tt.want)
		}
	}
}

func TestCalculateAllocation(t *testing.T) {
	p := Portfolio{BaseFree: 0.5, BaseLocked: 0, QuoteFree: 1000, QuoteLocked: 0, Price: 2000}
	basePct, quotePct := CalculateAllocation(p)
	if math.Abs(basePct-50) > 0.001 || math.Abs(quotePct-50) > 0.001 {
		t.Errorf("CalculateAllocation() = (%v, %v), want (50, 50)", basePct, quotePct)
	}

	p = Portfolio{}
	basePct, quotePct = CalculateAllocation(p)
	if basePct != 0 || quotePct != 0 {
		t.Errorf("CalculateAllocation() zero = (%v, %v), want (0, 0)", basePct, quotePct)
	}
}
