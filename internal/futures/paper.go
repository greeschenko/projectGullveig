package futures

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sync"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/utils"
)

// PaperPosition is a signed paper position for one symbol.
type PaperPosition struct {
	Qty      float64 `json:"qty"`
	AvgEntry float64 `json:"avgEntry"`
}

// PaperState is the persisted paper account state.
type PaperState struct {
	Positions      map[string]PaperPosition `json:"positions"`
	LastPrices     map[string]float64       `json:"lastPrices"`
	InitialCapital float64                  `json:"initialCapital"`
	Realized       float64                  `json:"realized"`
	Fees           float64                  `json:"fees"`
	Orders         int                      `json:"orders"`
	Trades         int                      `json:"trades"`
	Wins           int                      `json:"wins"`
}

// PaperSnapshot is a point-in-time account summary.
type PaperSnapshot struct {
	Equity     float64 `json:"equity"`
	Initial    float64 `json:"initial"`
	Realized   float64 `json:"realized"`
	Unrealized float64 `json:"unrealized"`
	Fees       float64 `json:"fees"`
	Orders     int     `json:"orders"`
	Trades     int     `json:"trades"`
	Wins       int     `json:"wins"`
	ReturnPct  float64 `json:"returnPct"`
}

// PaperBroker implements Broker using real market prices from a kline source
// but simulated execution/positions (no keys, no risk). State is persisted.
type PaperBroker struct {
	source    Broker
	feeRate   float64
	statePath string

	mu sync.Mutex
	st PaperState
}

func NewPaperBroker(source Broker, capital, feeRate float64, statePath string) (*PaperBroker, error) {
	p := &PaperBroker{
		source: source, feeRate: feeRate, statePath: statePath,
		st: PaperState{
			Positions: map[string]PaperPosition{}, LastPrices: map[string]float64{},
			InitialCapital: capital,
		},
	}
	if statePath != "" {
		if data, err := os.ReadFile(statePath); err == nil {
			var loaded PaperState
			if json.Unmarshal(data, &loaded) == nil {
				if loaded.Positions == nil {
					loaded.Positions = map[string]PaperPosition{}
				}
				if loaded.LastPrices == nil {
					loaded.LastPrices = map[string]float64{}
				}
				if loaded.InitialCapital <= 0 {
					loaded.InitialCapital = capital
				}
				p.st = loaded
			}
		}
	}
	return p, nil
}

func (p *PaperBroker) Klines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error) {
	ks, err := p.source.Klines(ctx, symbol, interval, limit)
	if err != nil {
		return nil, err
	}
	if len(ks) > 0 {
		p.mu.Lock()
		p.st.LastPrices[symbol] = ks[len(ks)-1].Close
		p.mu.Unlock()
	}
	return ks, nil
}

func signOf(x float64) float64 {
	if x >= 0 {
		return 1
	}
	return -1
}

func (p *PaperBroker) PlaceMarket(_ context.Context, symbol string, side exchange.OrderSide, qty float64, reduceOnly bool) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if qty <= 0 {
		return "", fmt.Errorf("non-positive qty")
	}
	price := p.st.LastPrices[symbol]
	if price <= 0 {
		return "", fmt.Errorf("no price for %s", symbol)
	}
	fee := price * qty * p.feeRate
	p.st.Fees += fee
	p.st.Orders++

	sign := 1.0
	if side == exchange.OrderSideSell {
		sign = -1
	}
	pos := p.st.Positions[symbol]
	old := pos.Qty
	newQty := old + sign*qty

	if old == 0 || (old > 0) == (sign > 0) {
		if old == 0 {
			pos.AvgEntry = price
		} else {
			pos.AvgEntry = (math.Abs(old)*pos.AvgEntry + qty*price) / (math.Abs(old) + qty)
		}
	} else {
		closeQty := math.Min(qty, math.Abs(old))
		pnl := (price - pos.AvgEntry) * closeQty * signOf(old)
		p.st.Realized += pnl
		p.st.Trades++
		if pnl > 0 {
			p.st.Wins++
		}
		if qty > math.Abs(old) {
			pos.AvgEntry = price // flipped to opposite direction
		} else if newQty == 0 {
			pos.AvgEntry = 0
		}
	}

	pos.Qty = newQty
	if math.Abs(pos.Qty) < 1e-12 {
		pos.Qty = 0
		pos.AvgEntry = 0
	}
	p.st.Positions[symbol] = pos
	p.persistLocked()
	return fmt.Sprintf("paper-%d", p.st.Orders), nil
}

func (p *PaperBroker) Position(_ context.Context, symbol string) (float64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st.Positions[symbol].Qty, nil
}

func (p *PaperBroker) Snapshot() PaperSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	var unreal float64
	for sym, pos := range p.st.Positions {
		if pos.Qty == 0 {
			continue
		}
		price := p.st.LastPrices[sym]
		unreal += (price - pos.AvgEntry) * pos.Qty
	}
	equity := p.st.InitialCapital + p.st.Realized + unreal - p.st.Fees
	s := PaperSnapshot{
		Equity: equity, Initial: p.st.InitialCapital, Realized: p.st.Realized,
		Unrealized: unreal, Fees: p.st.Fees, Orders: p.st.Orders, Trades: p.st.Trades, Wins: p.st.Wins,
	}
	if p.st.InitialCapital > 0 {
		s.ReturnPct = (equity - p.st.InitialCapital) / p.st.InitialCapital * 100
	}
	return s
}

func (p *PaperBroker) persistLocked() {
	if p.statePath == "" {
		return
	}
	data, err := json.MarshalIndent(p.st, "", "  ")
	if err != nil {
		return
	}
	_ = utils.WriteFileAtomic(p.statePath, data, 0644)
}
