package wallet

import (
	"math"
	"testing"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestNewFunds(t *testing.T) {
	l := New(1000, 0.5, 2000)
	if !approx(l.QuoteFree(), 1000) {
		t.Errorf("QuoteFree = %v, want 1000", l.QuoteFree())
	}
	if !approx(l.BaseFree(), 0.5) {
		t.Errorf("BaseFree = %v, want 0.5", l.BaseFree())
	}
	// Initial worth at 2000 = 1000 + 0.5*2000 = 2000
	if !approx(l.NetWorth(2000), 2000) {
		t.Errorf("NetWorth = %v, want 2000", l.NetWorth(2000))
	}
}

func TestLockQuote(t *testing.T) {
	l := New(100, 0, 1)
	if err := l.LockQuote(40); err != nil {
		t.Fatal(err)
	}
	if !approx(l.QuoteFree(), 60) || !approx(l.QuoteLocked(), 40) {
		t.Errorf("after lock: free=%v locked=%v", l.QuoteFree(), l.QuoteLocked())
	}
	if err := l.LockQuote(1000); err == nil {
		t.Fatal("expected insufficient quote error")
	}
	if !approx(l.QuoteFree(), 60) || !approx(l.QuoteLocked(), 40) {
		t.Error("failed lock must not change balances")
	}
}

func TestLockBase(t *testing.T) {
	l := New(0, 1, 100)
	if err := l.LockBase(0.4); err != nil {
		t.Fatal(err)
	}
	if !approx(l.BaseFree(), 0.6) || !approx(l.BaseLocked(), 0.4) {
		t.Errorf("after lock: free=%v locked=%v", l.BaseFree(), l.BaseLocked())
	}
	if err := l.LockBase(5); err == nil {
		t.Fatal("expected insufficient base error")
	}
}

func TestFillBuy(t *testing.T) {
	l := New(1000, 0, 2000)
	if err := l.LockQuote(2000 * 0.05); err != nil {
		t.Fatal(err)
	}
	if err := l.FillBuy(2000, 0.05, 0.1); err != nil {
		t.Fatal(err)
	}
	if !approx(l.QuoteLocked(), 0) {
		t.Errorf("QuoteLocked = %v, want 0", l.QuoteLocked())
	}
	if !approx(l.BaseFree(), 0.05) {
		t.Errorf("BaseFree = %v, want 0.05", l.BaseFree())
	}
	if !approx(l.Fees(), 0.1) {
		t.Errorf("Fees = %v, want 0.1", l.Fees())
	}
	if !approx(l.Unrealized(2000), 0) {
		t.Errorf("Unrealized at buy price = %v, want 0", l.Unrealized(2000))
	}
}

func TestFillBuyRequiresLock(t *testing.T) {
	l := New(1000, 0, 2000)
	if err := l.FillBuy(2000, 0.05, 0); err == nil {
		t.Fatal("expected error filling buy without locked quote")
	}
}

func TestFillSellProfit(t *testing.T) {
	l := New(1000, 0, 2000)
	_ = l.LockQuote(2000 * 0.05)
	_ = l.FillBuy(2000, 0.05, 0)

	_ = l.LockBase(0.05)
	if err := l.FillSell(2100, 0.05, 0); err != nil {
		t.Fatal(err)
	}
	// proceeds 105, cost basis 100, realized 5
	if !approx(l.Realized(), 5) {
		t.Errorf("Realized = %v, want 5", l.Realized())
	}
	if !approx(l.BaseFree(), 0) || !approx(l.BaseLocked(), 0) {
		t.Errorf("base should be empty, free=%v locked=%v", l.BaseFree(), l.BaseLocked())
	}
}

func TestFillSellLoss(t *testing.T) {
	l := New(1000, 0, 2000)
	_ = l.LockQuote(2000 * 0.05)
	_ = l.FillBuy(2000, 0.05, 0)

	_ = l.LockBase(0.05)
	if err := l.FillSell(1900, 0.05, 0); err != nil {
		t.Fatal(err)
	}
	// proceeds 95, cost basis 100, realized -5
	if !approx(l.Realized(), -5) {
		t.Errorf("Realized = %v, want -5", l.Realized())
	}
}

func TestFillSellRequiresLock(t *testing.T) {
	l := New(1000, 0.1, 2000)
	// base is free, not locked
	if err := l.FillSell(2000, 0.05, 0); err == nil {
		t.Fatal("expected error filling sell without locked base")
	}
}

func TestCancelBuyRestoresQuote(t *testing.T) {
	l := New(100, 0, 1)
	_ = l.LockQuote(30)
	l.CancelBuy(10, 3) // 10*3 = 30
	if !approx(l.QuoteFree(), 100) || !approx(l.QuoteLocked(), 0) {
		t.Errorf("after cancel: free=%v locked=%v", l.QuoteFree(), l.QuoteLocked())
	}
}

func TestCancelSellRestoresBase(t *testing.T) {
	l := New(0, 1, 100)
	_ = l.LockBase(0.3)
	l.CancelSell(0.3)
	if !approx(l.BaseFree(), 1) || !approx(l.BaseLocked(), 0) {
		t.Errorf("after cancel: free=%v locked=%v", l.BaseFree(), l.BaseLocked())
	}
}

func TestSnapshot(t *testing.T) {
	l := New(1000, 0.5, 2000)
	s := l.Snapshot(2000)
	if !approx(s.NetWorth, 2000) {
		t.Errorf("snapshot networth = %v, want 2000", s.NetWorth)
	}
	if !approx(s.BaseFree, 0.5) || !approx(s.QuoteFree, 1000) {
		t.Errorf("unexpected snapshot: %+v", s)
	}
}

func TestConcurrentSafety(t *testing.T) {
	l := New(1e9, 1e6, 1)
	done := make(chan bool)
	for i := 0; i < 4; i++ {
		go func() {
			for j := 0; j < 1000; j++ {
				_ = l.LockQuote(1)
				l.UnlockQuote(1)
				_ = l.LockBase(0.001)
				l.UnlockBase(0.001)
				_ = l.NetWorth(1)
			}
			done <- true
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
}
