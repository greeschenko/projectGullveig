package exchange

import (
	"context"
	"sync"
	"time"
)

// rateLimiter is a simple token-bucket limiter used to keep request bursts
// within Binance rate limits. It blocks until a token is available or the
// context is cancelled.
type rateLimiter struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	refill   float64 // tokens per second
	last     time.Time

	// injectable for tests
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func newRateLimiter(capacity, refillPerSecond float64) *rateLimiter {
	return &rateLimiter{
		tokens:   capacity,
		capacity: capacity,
		refill:   refillPerSecond,
		last:     time.Now(),
		now:      time.Now,
		sleep:    sleepCtx,
	}
}

// Wait blocks until a token is available or ctx is done.
func (l *rateLimiter) Wait(ctx context.Context) error {
	l.mu.Lock()
	l.refillLocked()
	if l.tokens >= 1 {
		l.tokens--
		l.mu.Unlock()
		return nil
	}
	need := 1 - l.tokens
	wait := time.Duration(need / l.refill * float64(time.Second))
	l.mu.Unlock()

	if err := l.sleep(ctx, wait); err != nil {
		return err
	}

	l.mu.Lock()
	l.refillLocked()
	if l.tokens < 1 {
		l.tokens = 1
	}
	l.tokens--
	l.mu.Unlock()
	return nil
}

func (l *rateLimiter) refillLocked() {
	now := l.now()
	elapsed := now.Sub(l.last).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * l.refill
		if l.tokens > l.capacity {
			l.tokens = l.capacity
		}
		l.last = now
	}
}

// sleepCtx waits for d or until ctx is cancelled.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
