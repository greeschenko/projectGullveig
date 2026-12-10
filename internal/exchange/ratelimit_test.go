package exchange

import (
	"context"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/config"
)

func minimalTestConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Mode = "testnet"
	cfg.API.Testnet.Key = "k"
	cfg.API.Testnet.Secret = "s"
	cfg.API.Testnet.Endpoint = "https://testnet.binance.vision"
	return cfg
}

func newTestLimiter(capacity, refill float64) (*rateLimiter, *time.Time, *[]time.Duration) {
	clock := time.Unix(1000, 0)
	clockPtr := &clock
	var slept []time.Duration

	l := newRateLimiter(capacity, refill)
	l.now = func() time.Time { return *clockPtr }
	l.last = *clockPtr
	l.sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		*clockPtr = clockPtr.Add(d)
		return ctx.Err()
	}
	return l, clockPtr, &slept
}

func TestRateLimiterAllowsWithinCapacity(t *testing.T) {
	l, _, slept := newTestLimiter(2, 1)
	ctx := context.Background()

	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 0 {
		t.Fatalf("expected no sleeping within capacity, slept %v", *slept)
	}
}

func TestRateLimiterWaitsWhenEmpty(t *testing.T) {
	l, _, slept := newTestLimiter(1, 1)
	ctx := context.Background()

	if err := l.Wait(ctx); err != nil { // consumes the single token
		t.Fatal(err)
	}
	if err := l.Wait(ctx); err != nil { // must wait ~1s for a refill
		t.Fatal(err)
	}
	if len(*slept) != 1 {
		t.Fatalf("expected exactly one sleep, got %d", len(*slept))
	}
	if (*slept)[0] < 900*time.Millisecond {
		t.Fatalf("expected ~1s wait, got %v", (*slept)[0])
	}
}

func TestRateLimiterRefillClampsToCapacity(t *testing.T) {
	l, clock, _ := newTestLimiter(2, 1)
	l.mu.Lock()
	*clock = clock.Add(100 * time.Second)
	l.refillLocked()
	tokens := l.tokens
	l.mu.Unlock()
	if tokens != 2 {
		t.Fatalf("tokens should clamp to capacity 2, got %v", tokens)
	}
}

func TestRateLimiterContextCancel(t *testing.T) {
	l := newRateLimiter(0, 1) // never refills to a usable token at capacity 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := l.Wait(ctx); err == nil {
		t.Fatal("expected context cancellation error")
	}
}

func TestNewBinanceClientHasRateLimiter(t *testing.T) {
	cfg := minimalTestConfig()
	c, err := NewBinanceClient(cfg)
	if err != nil {
		t.Fatalf("NewBinanceClient failed: %v", err)
	}
	if c.limiter == nil {
		t.Fatal("expected a rate limiter to be configured")
	}
}
