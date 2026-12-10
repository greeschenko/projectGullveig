package backtest

import (
	"strings"
	"testing"
)

func TestLoadPricesPlain(t *testing.T) {
	prices, err := LoadPrices(strings.NewReader("100\n101.5\n# comment\n\n99\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []float64{100, 101.5, 99}
	if len(prices) != len(want) {
		t.Fatalf("got %d prices, want %d", len(prices), len(want))
	}
	for i := range want {
		if prices[i] != want[i] {
			t.Errorf("price[%d] = %v, want %v", i, prices[i], want[i])
		}
	}
}

func TestLoadPricesCSV(t *testing.T) {
	prices, err := LoadPrices(strings.NewReader("100,2024-01-01\n200,2024-01-02\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(prices) != 2 || prices[0] != 100 || prices[1] != 200 {
		t.Fatalf("unexpected prices: %v", prices)
	}
}

func TestLoadPricesInvalid(t *testing.T) {
	if _, err := LoadPrices(strings.NewReader("100\nnot-a-number\n")); err == nil {
		t.Fatal("expected error on invalid price")
	}
}
