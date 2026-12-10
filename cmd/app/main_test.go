package main

import (
	"context"
	"errors"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
)

// failingAccountClient fails GetAccount to verify balance-fetch errors propagate.
type failingAccountClient struct {
	exchange.Client
}

func (c *failingAccountClient) GetAccount(_ context.Context) (map[string]*exchange.Balance, error) {
	return nil, errors.New("boom")
}

// countingAccountClient counts GetAccount calls and returns a fixed account.
type countingAccountClient struct {
	exchange.Client
	calls int
}

func (c *countingAccountClient) GetAccount(_ context.Context) (map[string]*exchange.Balance, error) {
	c.calls++
	return map[string]*exchange.Balance{
		"ETH":  {Asset: "ETH", Free: 1, Locked: 0},
		"USDT": {Asset: "USDT", Free: 2, Locked: 0},
	}, nil
}

func TestGetBalances_ReturnsErrorWhenAccountFails(t *testing.T) {
	client := &failingAccountClient{}
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err == nil {
		t.Fatal("expected error when GetAccount fails")
	}
	if base != nil || quote != nil {
		t.Fatal("expected nil balances when fetch fails")
	}
}

func TestGetBalances_ReturnsErrorWhenAssetMissing(t *testing.T) {
	client := exchange.NewMockClient() // has ETH + USDT only
	_, _, err := getBalances(context.Background(), client, "BTC", "USDT")
	if err == nil {
		t.Fatal("expected error when base asset is missing")
	}
}

func TestGetBalances_SingleAccountCall(t *testing.T) {
	client := &countingAccountClient{}
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.calls != 1 {
		t.Fatalf("GetAccount called %d times, want exactly 1", client.calls)
	}
	if base == nil || quote == nil {
		t.Fatal("expected non-nil balances")
	}
}

func TestGetBalances_ReturnsBothBalances(t *testing.T) {
	client := exchange.NewMockClient()
	base, quote, err := getBalances(context.Background(), client, "ETH", "USDT")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if base.Asset != "ETH" || quote.Asset != "USDT" {
		t.Fatalf("unexpected assets: %s, %s", base.Asset, quote.Asset)
	}
}
