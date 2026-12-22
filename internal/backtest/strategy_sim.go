package backtest

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

// StrategySimConfig controls an isolated full-strategy backtest. The
// simulation uses its own ledger/broker and never touches the live manager,
// account balances or real budgets.
type StrategySimConfig struct {
	Strategy    string
	Symbol      string
	Params      map[string]any
	BudgetQuote float64
	BudgetBase  float64
	FeeRate     float64
}

// StrategySimResult is returned by RunStrategy for all strategies.
type StrategySimResult struct {
	Strategy          string                     `json:"strategy"`
	Symbol            string                     `json:"symbol"`
	BarInterval       string                     `json:"barInterval,omitempty"`
	StrategyParams    map[string]any             `json:"strategyParams,omitempty"`
	Bars              int                        `json:"bars"`
	StartPrice        float64                    `json:"startPrice"`
	EndPrice          float64                    `json:"endPrice"`
	BudgetQuote       float64                    `json:"budgetQuote"`
	BudgetBase        float64                    `json:"budgetBase"`
	InitWorth         float64                    `json:"initWorth"`
	NetWorthEnd       float64                    `json:"netWorthEnd"`
	Profit            float64                    `json:"profit"`
	ReturnPct         float64                    `json:"returnPct"`
	RealizedGross     float64                    `json:"realizedGross"`
	RealizedNet       float64                    `json:"realizedNet"`
	Unrealized        float64                    `json:"unrealized"`
	Fees              float64                    `json:"fees"`
	Fills             int                        `json:"fills"`
	Buys              int                        `json:"buys"`
	Sells             int                        `json:"sells"`
	WinningSells      int                        `json:"winningSells"`
	LosingSells       int                        `json:"losingSells"`
	RoundTrips        int                        `json:"RoundTrips"` // compat with legacy backtest response
	Wins              int                        `json:"Wins"`
	WinRate           float64                    `json:"WinRate"`
	RealizedPnL       float64                    `json:"RealizedPnL"`
	AvgPerTrip        float64                    `json:"AvgPerTrip"`
	MaxDrawdown       float64                    `json:"MaxDrawdown"`
	MaxDrawdownPct    float64                    `json:"maxDrawdownPct"`
	FinalEquity       float64                    `json:"FinalEquity"`
	Position          float64                    `json:"position"`
	ProtectionShifts  int                        `json:"protectionShifts"`
	ProtectionPauses  int                        `json:"protectionPauses"`
	ProtectionResumes int                        `json:"protectionResumes"`
	Events            []strategy.ProtectionEvent `json:"events,omitempty"`
	Equity            []float64                  `json:"equity,omitempty"`
}

type simOrder struct {
	id    string
	side  exchange.OrderSide
	price float64
	qty   float64
}

type strategySimBroker struct {
	seq     int
	orders  map[string]simOrder
	filters exchange.SymbolFilters
}

func (b *strategySimBroker) PlaceLimit(_ context.Context, side exchange.OrderSide, price, qty float64) (string, error) {
	b.seq++
	id := fmt.Sprintf("sim-%d", b.seq)
	b.orders[id] = simOrder{id: id, side: side, price: price, qty: qty}
	return id, nil
}

func (b *strategySimBroker) Cancel(_ context.Context, orderID string) error {
	delete(b.orders, orderID)
	return nil
}

func (b *strategySimBroker) Filters() exchange.SymbolFilters { return b.filters }

func newStrategyForSim(name string, broker strategy.Broker) (strategy.Strategy, error) {
	switch name {
	case "", "grid":
		return strategy.NewGrid(broker), nil
	case "grid_guarded":
		return strategy.NewGuardedGrid(broker), nil
	case "dca":
		return strategy.NewDCA(broker), nil
	case "momentum":
		return strategy.NewMomentum(broker), nil
	default:
		return nil, fmt.Errorf("unknown strategy %q", name)
	}
}

// RunStrategy simulates a strategy over candles using the real Strategy
// implementation with an isolated ledger and synthetic broker. On each candle
// existing resting orders that cross the candle range fill, then OnTick runs
// with the candle close (no lookahead; newly placed orders can only fill on a
// future candle).
func RunStrategy(candles []exchange.Kline, cfg StrategySimConfig) (StrategySimResult, error) {
	res := StrategySimResult{Strategy: cfg.Strategy, Symbol: cfg.Symbol, StrategyParams: cfg.Params}
	if res.Strategy == "" {
		res.Strategy = "grid"
	}
	if len(candles) < 2 {
		return res, fmt.Errorf("need at least 2 candles")
	}
	if cfg.FeeRate < 0 {
		return res, fmt.Errorf("fee rate must be >= 0")
	}
	if cfg.BudgetQuote <= 0 {
		cfg.BudgetQuote = 10000
	}
	first := candles[0].Close
	if first <= 0 {
		return res, fmt.Errorf("invalid first candle price")
	}
	if cfg.BudgetBase <= 0 {
		cfg.BudgetBase = cfg.BudgetQuote / first * 0.5
	}
	broker := &strategySimBroker{
		orders:  map[string]simOrder{},
		filters: exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.0001, MinNotional: 1},
	}
	ledger := wallet.New(cfg.BudgetQuote, cfg.BudgetBase, first)
	ledger.SetFeeOverdraft(true)
	res.BudgetQuote, res.BudgetBase = cfg.BudgetQuote, cfg.BudgetBase
	res.InitWorth = ledger.NetWorth(first)
	res.StartPrice = first
	res.Bars = len(candles)

	strat, err := newStrategyForSim(cfg.Strategy, broker)
	if err != nil {
		return res, err
	}
	params := map[string]any{}
	for k, v := range cfg.Params {
		params[k] = v
	}
	baseTime := candles[0].OpenTime
	if baseTime.IsZero() {
		baseTime = time.Unix(1700000000, 0).UTC()
	}
	ctx := context.Background()
	if err := strat.Init(ctx, strategy.Market{Symbol: cfg.Symbol, Price: first, Time: baseTime}, params, ledger); err != nil {
		return res, err
	}

	equity := make([]float64, 0, len(candles)-1)
	for i := 1; i < len(candles); i++ {
		c := candles[i]
		var ids []string
		for id := range broker.orders {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			o, ok := broker.orders[id]
			if !ok {
				continue
			}
			filled := false
			if o.side == exchange.OrderSideBuy {
				filled = c.Low <= o.price
			} else if c.High >= o.price {
				filled = true
			}
			if !filled {
				continue
			}
			delete(broker.orders, id)
			realizedBefore := ledger.Realized()
			fee := o.price * o.qty * cfg.FeeRate
			if err := strat.OnFill(ctx, strategy.Fill{
				OrderID: o.id, Symbol: cfg.Symbol, Side: o.side, Price: o.price, Qty: o.qty, Fee: fee,
			}); err != nil {
				return res, fmt.Errorf("fill %s: %w", o.id, err)
			}
			res.Fills++
			if o.side == exchange.OrderSideBuy {
				res.Buys++
			} else {
				res.Sells++
				if delta := ledger.Realized() - realizedBefore; delta > 0 {
					res.WinningSells++
				} else if delta < 0 {
					res.LosingSells++
				}
			}
		}
		tickTime := c.OpenTime
		if tickTime.IsZero() {
			tickTime = baseTime.Add(time.Duration(i) * time.Hour)
		}
		if err := strat.OnTick(ctx, strategy.Market{Symbol: cfg.Symbol, Price: c.Close, Time: tickTime}); err != nil {
			return res, fmt.Errorf("tick %d: %w", i, err)
		}
		equity = append(equity, ledger.NetWorth(c.Close))
	}
	if len(candles) > 0 {
		res.EndPrice = candles[len(candles)-1].Close
	}
	snap := ledger.Snapshot(res.EndPrice)
	res.NetWorthEnd = snap.NetWorth
	res.Profit = snap.NetWorth - res.InitWorth
	if res.InitWorth > 0 {
		res.ReturnPct = res.Profit / res.InitWorth * 100
	}
	res.RealizedGross = snap.RealizedGross
	res.RealizedNet = snap.RealizedNet
	res.Unrealized = snap.Unrealized
	res.Fees = snap.Fees
	res.Position = snap.BaseFree + snap.BaseLocked
	res.Equity = equity
	res.RoundTrips = res.Sells
	res.Wins = res.WinningSells
	if res.Sells > 0 {
		res.WinRate = float64(res.WinningSells) / float64(res.Sells) * 100
		res.AvgPerTrip = res.RealizedGross / float64(res.Sells)
	}
	res.RealizedPnL = res.RealizedGross
	res.FinalEquity = res.NetWorthEnd
	res.MaxDrawdown, res.MaxDrawdownPct = drawdowns(equity)

	if rep, ok := strat.(strategy.ProtectionReporter); ok {
		for _, ev := range rep.DrainEvents() {
			res.Events = append(res.Events, ev)
			switch ev.Type {
			case "grid.shifted":
				res.ProtectionShifts++
			case "grid.paused", "guard.paused":
				res.ProtectionPauses++
			case "grid.resumed", "guard.resumed":
				res.ProtectionResumes++
			}
		}
	}
	return res, nil
}

func drawdowns(equity []float64) (absMax, pctMax float64) {
	peak := 0.0
	for _, v := range equity {
		if v > peak {
			peak = v
		}
		if dd := peak - v; dd > absMax {
			absMax = dd
		}
		if peak > 0 {
			if pct := (peak - v) / peak * 100; pct > pctMax {
				pctMax = pct
			}
		}
	}
	return absMax, pctMax
}

// SyntheticKlines builds deterministic historical-like candles for a named
// market regime (range, low_vol, high_vol, trend_up, trend_down).
func SyntheticKlines(regime string, n int, basePrice float64, interval time.Duration) []exchange.Kline {
	if n <= 0 {
		n = 200
	}
	if basePrice <= 0 {
		basePrice = 100
	}
	if interval <= 0 {
		interval = time.Hour
	}
	start := time.Unix(1700000000, 0).UTC()
	out := make([]exchange.Kline, 0, n)
	prev := basePrice
	for i := 0; i < n; i++ {
		x := float64(i)
		var closeP, amp float64
		switch regime {
		case "low_vol":
			amp = 0.15
			closeP = basePrice + amp*basePrice/100*math.Sin(x*0.25)
		case "high_vol":
			amp = 1.5
			closeP = basePrice + amp*basePrice/100*(math.Sin(x*0.35)+0.4*math.Sin(x*0.8))
		case "trend_up":
			amp = 0.5
			closeP = basePrice*(1+0.002*x) + amp*basePrice/100*math.Sin(x*0.4)
		case "trend_down":
			amp = 0.5
			closeP = basePrice*(1-0.0015*x) + amp*basePrice/100*math.Sin(x*0.4)
		default: // range
			amp = 0.8
			closeP = basePrice + amp*basePrice/100*(0.6*math.Sin(x*0.22)+0.4*math.Sin(x*0.5))
		}
		if closeP <= 0 {
			closeP = basePrice * 0.1
		}
		openP := prev
		high := math.Max(openP, closeP) + basePrice*0.002*amp + basePrice*0.001*math.Abs(math.Sin(x*0.7))
		low := math.Min(openP, closeP) - basePrice*0.002*amp - basePrice*0.001*math.Abs(math.Cos(x*0.5))
		if low <= 0 {
			low = 0.000001
		}
		out = append(out, exchange.Kline{
			OpenTime: start.Add(time.Duration(i) * interval),
			Open:     openP, High: high, Low: low, Close: closeP,
			Volume: 100 + 20*math.Abs(math.Sin(x*0.3)),
		})
		prev = closeP
	}
	return out
}
