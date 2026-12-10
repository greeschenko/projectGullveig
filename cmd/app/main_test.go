package main

import (
	"context"
	"errors"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

// failingClient wraps a Client and fails GetBalance for a specific asset.
// Used to verify that a balance fetch failure is propagated as an error
// instead of returning nil balances that would later panic on field access.
type failingClient struct {
	exchange.Client
	failAsset string
}

func (c *failingClient) GetBalance(_ context.Context, asset string) (*exchange.Balance, error) {
	if asset == c.failAsset {
		return nil, errors.New("boom")
	}
	return &exchange.Balance{Asset: asset, Free: 1, Locked: 0}, nil
}

func TestGetBalances_ReturnsErrorWhenBaseFails(t *testing.T) {
	client := &failingClient{failAsset: "ETH"}
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err == nil {
		t.Fatal("expected error when base balance fetch fails")
	}
	if base != nil || quote != nil {
		t.Fatal("expected nil balances when fetch fails")
	}
}

func TestGetBalances_ReturnsErrorWhenQuoteFails(t *testing.T) {
	client := &failingClient{failAsset: "USDT"}
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err == nil {
		t.Fatal("expected error when quote balance fetch fails")
	}
	if base != nil || quote != nil {
		t.Fatal("expected nil balances when fetch fails")
	}
}

func TestGetBalances_ReturnsBothBalances(t *testing.T) {
	client := exchange.NewMockClient()
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if base == nil || quote == nil {
		t.Fatal("expected non-nil balances")
	}
	if base.Asset != "ETH" || quote.Asset != "USDT" {
		t.Fatalf("unexpected assets: %s, %s", base.Asset, quote.Asset)
	}
}
