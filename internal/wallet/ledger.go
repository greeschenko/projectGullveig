package wallet

import (
	"fmt"
	"sync"
)

// eps tolerates floating-point noise in locked/free balance comparisons.
const eps = 1e-9

// Ledger is a per-bot virtual wallet. It tracks free and locked balances for
// quote and base assets, cost basis, realized PnL and fees. This gives each bot
// an isolated budget instead of sharing the whole exchange account.
type Ledger struct {
	mu sync.Mutex

	quoteFree   float64
	quoteLocked float64
	baseFree    float64
	baseLocked  float64

	initialQuote float64
	initialBase  float64

	costBasis    float64 // total quote cost of all held base (excluding fees)
	initialWorth float64 // starting net worth at creation mark price
	realized     float64
	fees         float64
	// allowOverdraft is only used by isolated backtest simulations so a fee
	// can be charged even when all quote is locked by resting orders.
	allowOverdraft bool
}

// New creates a ledger funded with the given free quote and base balances.
// markPrice is used to seed the cost basis of the initially allocated base so
// that realized/unrealized PnL is measured from the bot's starting valuation.
func New(quote, base, markPrice float64) *Ledger {
	return &Ledger{
		quoteFree:    quote,
		baseFree:     base,
		initialQuote: quote,
		initialBase:  base,
		costBasis:    base * markPrice,
		initialWorth: quote + base*markPrice,
	}
}

// Assets.

func (l *Ledger) QuoteFree() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.quoteFree
}

func (l *Ledger) QuoteLocked() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.quoteLocked
}

func (l *Ledger) BaseFree() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.baseFree
}

func (l *Ledger) BaseLocked() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.baseLocked
}

func (l *Ledger) Realized() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.realized
}

// SetFeeOverdraft allows a buy fee to overdraw free quote (simulation only).
func (l *Ledger) SetFeeOverdraft(allow bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.allowOverdraft = allow
}

// InitialWorth returns the starting net worth at creation mark price.
func (l *Ledger) InitialWorth() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.initialWorth
}

func (l *Ledger) Fees() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fees
}

// Locking reserves funds for an open order.

func (l *Ledger) LockQuote(amount float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if amount < 0 {
		return fmt.Errorf("cannot lock negative quote: %v", amount)
	}
	if l.quoteFree+eps < amount {
		return fmt.Errorf("insufficient free quote: need %v, have %v", amount, l.quoteFree)
	}
	if amount > l.quoteFree {
		amount = l.quoteFree // clamp float noise
	}
	l.quoteFree -= amount
	l.quoteLocked += amount
	return nil
}

func (l *Ledger) LockBase(amount float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if amount < 0 {
		return fmt.Errorf("cannot lock negative base: %v", amount)
	}
	if l.baseFree+eps < amount {
		return fmt.Errorf("insufficient free base: need %v, have %v", amount, l.baseFree)
	}
	if amount > l.baseFree {
		amount = l.baseFree
	}
	l.baseFree -= amount
	l.baseLocked += amount
	return nil
}

func (l *Ledger) UnlockQuote(amount float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if amount > l.quoteLocked {
		amount = l.quoteLocked
	}
	l.quoteLocked -= amount
	l.quoteFree += amount
}

func (l *Ledger) UnlockBase(amount float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if amount > l.baseLocked {
		amount = l.baseLocked
	}
	l.baseLocked -= amount
	l.baseFree += amount
}

// FillBuy settles a filled buy order whose quote cost was already locked.
func (l *Ledger) FillBuy(price, qty, fee float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	lockedCost := price * qty
	if l.quoteLocked+eps < lockedCost {
		return fmt.Errorf("fill buy exceeds locked quote: need %v, locked %v", lockedCost, l.quoteLocked)
	}
	if lockedCost > l.quoteLocked {
		lockedCost = l.quoteLocked
	}
	if l.quoteFree+eps < fee && !l.allowOverdraft {
		return fmt.Errorf("insufficient free quote for fee: need %v, have %v", fee, l.quoteFree)
	}
	if fee > l.quoteFree && !l.allowOverdraft {
		fee = l.quoteFree
	}

	l.quoteLocked -= lockedCost
	l.quoteFree -= fee
	l.baseFree += qty
	l.costBasis += lockedCost
	l.fees += fee
	return nil
}

// FillSell settles a filled sell order whose base qty was already locked.
func (l *Ledger) FillSell(price, qty, fee float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.baseLocked+eps < qty {
		return fmt.Errorf("fill sell exceeds locked base: need %v, locked %v", qty, l.baseLocked)
	}
	if qty > l.baseLocked {
		qty = l.baseLocked
	}

	proceeds := price * qty
	held := l.baseFree + l.baseLocked
	var costRemoved float64
	if held > 0 {
		costRemoved = l.costBasis / held * qty
	}

	l.baseLocked -= qty
	l.quoteFree += proceeds - fee
	l.costBasis -= costRemoved
	if l.costBasis < 0 {
		l.costBasis = 0
	}
	l.realized += proceeds - costRemoved
	l.fees += fee
	return nil
}

// CancelBuy releases quote locked for an unfilled buy order.
func (l *Ledger) CancelBuy(price, qty float64) {
	l.UnlockQuote(price * qty)
}

// CancelSell releases base locked for an unfilled sell order.
func (l *Ledger) CancelSell(qty float64) {
	l.UnlockBase(qty)
}

// NetWorth is the total portfolio value at the given price.
func (l *Ledger) NetWorth(price float64) float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.quoteFree + l.quoteLocked + (l.baseFree+l.baseLocked)*price
}

// Unrealized is the open PnL of held base against its cost basis.
func (l *Ledger) Unrealized(price float64) float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return (l.baseFree+l.baseLocked)*price - l.costBasis
}

// Snapshot is a point-in-time view of the ledger.
type Snapshot struct {
	QuoteFree     float64
	QuoteLocked   float64
	BaseFree      float64
	BaseLocked    float64
	CostBasis     float64
	NetWorth      float64
	Realized      float64 // gross realized PnL (before fees)
	RealizedGross float64
	RealizedNet   float64
	Unrealized    float64
	Fees          float64
}

func (l *Ledger) Snapshot(price float64) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Snapshot{
		QuoteFree:     l.quoteFree,
		QuoteLocked:   l.quoteLocked,
		BaseFree:      l.baseFree,
		BaseLocked:    l.baseLocked,
		CostBasis:     l.costBasis,
		NetWorth:      l.quoteFree + l.quoteLocked + (l.baseFree+l.baseLocked)*price,
		Realized:      l.realized,
		RealizedGross: l.realized,
		RealizedNet:   l.realized - l.fees,
		Unrealized:    (l.baseFree+l.baseLocked)*price - l.costBasis,
		Fees:          l.fees,
	}
}
