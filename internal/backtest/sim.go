package backtest

import (
	"context"
	"sort"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

// SimConfig controls a grid simulation.
type SimConfig struct {
	GridSize    int
	TradeAmount float64
	FeeRate     float64
	BudgetQuote float64
	BudgetBase  float64
	PriceRange  float64
	// Protection enables the same grid protection controller used live.
	// Zero value disables all protection rules.
	Protection strategy.GridProtection
}

// SimResult is the outcome of a grid simulation over a candle series.
type SimResult struct {
	InitWorth         float64
	NetWorthEnd       float64
	Profit            float64
	Realized          float64
	Unrealized        float64
	Fees              float64
	Fills             int
	Buys              int
	Sells             int
	MaxDrawdownPct    float64
	Equity            []float64
	WinningSells      int
	LosingSells       int
	ProtectionShifts  int
	ProtectionPauses  int
	ProtectionResumes int
}

type simBroker struct {
	orders  map[string]*strategy.OrderView
	seq     int
	filters exchange.SymbolFilters
}

func (b *simBroker) PlaceLimit(_ context.Context, side exchange.OrderSide, price, qty float64) (string, error) {
	b.seq++
	id := "sim-" + itoa(b.seq)
	b.orders[id] = &strategy.OrderView{ID: id, Side: side, Price: price, Qty: qty}
	return id, nil
}

func (b *simBroker) Cancel(_ context.Context, orderID string) error {
	delete(b.orders, orderID)
	return nil
}

func (b *simBroker) Filters() exchange.SymbolFilters {
	return b.filters
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// RunGrid simulates the real strategy.Grid over candles. A limit order fills in
// a candle if its price is within [low, high]; newly placed orders are only
// eligible from the next candle (avoids intrabar re-fill loops).
func RunGrid(candles []exchange.Kline, cfg SimConfig) (SimResult, error) {
	var res SimResult
	if len(candles) < 2 || cfg.GridSize <= 0 || cfg.TradeAmount <= 0 || cfg.PriceRange <= 0 {
		return res, nil
	}

	broker := &simBroker{
		orders:  make(map[string]*strategy.OrderView),
		filters: exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.0001, MinNotional: 5},
	}
	first := candles[0].Close
	ledger := wallet.New(cfg.BudgetQuote, cfg.BudgetBase, first)
	ledger.SetFeeOverdraft(true)
	res.InitWorth = ledger.NetWorth(first)

	grid := strategy.NewGrid(broker)
	prot := cfg.Protection
	params := map[string]any{
		"priceRange":               cfg.PriceRange,
		"gridSize":                 cfg.GridSize,
		"tradeAmount":              cfg.TradeAmount,
		"maxLoss":                  prot.MaxLoss,
		"maxLossPct":               prot.MaxLossPct,
		"maxShifts":                float64(prot.MaxShifts),
		"pauseDuration":            prot.PauseDuration.Seconds(),
		"priceChangeThreshold":     prot.PriceChangeThreshold,
		"shiftThresholdMultiplier": prot.ShiftThresholdMultiplier,
		"minShiftInterval":         prot.MinShiftInterval.Seconds(),
	}
	baseTime := time.Unix(1700000000, 0).UTC()
	if len(candles) > 0 && !candles[0].OpenTime.IsZero() {
		baseTime = candles[0].OpenTime
	}
	if err := grid.Init(context.Background(), strategy.Market{Symbol: "SIM", Price: first, Time: baseTime}, params, ledger); err != nil {
		return res, err
	}

	ctx := context.Background()
	equity := make([]float64, 0, len(candles)-1)

	for i := 1; i < len(candles); i++ {
		c := candles[i]

		// Snapshot orders existing at candle start.
		snap := make([]strategy.OrderView, 0, len(broker.orders))
		for _, o := range broker.orders {
			snap = append(snap, *o)
		}
		sort.Slice(snap, func(a, b int) bool { return snap[a].Price < snap[b].Price })

		for _, o := range snap {
			if _, ok := broker.orders[o.ID]; !ok {
				continue // removed by a previous OnFill this candle
			}
			filled := (o.Side == exchange.OrderSideBuy && c.Low <= o.Price) ||
				(o.Side == exchange.OrderSideSell && c.High >= o.Price)
			if !filled {
				continue
			}
			delete(broker.orders, o.ID)
			fee := o.Price * o.Qty * cfg.FeeRate
			realizedBefore := ledger.Realized()
			if err := grid.OnFill(ctx, strategy.Fill{
				OrderID: o.ID, Symbol: "SIM", Side: o.Side, Price: o.Price, Qty: o.Qty, Fee: fee,
			}); err != nil {
				return res, err
			}
			res.Fills++
			if o.Side == exchange.OrderSideBuy {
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

		candleTime := c.OpenTime
		if candleTime.IsZero() {
			candleTime = baseTime.Add(time.Duration(i) * time.Hour)
		}
		if err := grid.OnTick(ctx, strategy.Market{Symbol: "SIM", Price: c.Close, Time: candleTime}); err != nil {
			return res, err
		}
		equity = append(equity, ledger.NetWorth(c.Close))
	}
	for _, ev := range grid.DrainEvents() {
		switch ev.Type {
		case "grid.shifted":
			res.ProtectionShifts++
		case "grid.paused":
			res.ProtectionPauses++
		case "grid.resumed":
			res.ProtectionResumes++
		}
	}

	res.Equity = equity
	res.NetWorthEnd = equity[len(equity)-1]
	res.Profit = res.NetWorthEnd - res.InitWorth
	res.Realized = ledger.Realized()
	res.Unrealized = ledger.Unrealized(candles[len(candles)-1].Close)
	res.Fees = ledger.Fees()
	res.MaxDrawdownPct = maxDrawdownPct(equity)
	return res, nil
}

func maxDrawdownPct(equity []float64) float64 {
	peak := 0.0
	maxDD := 0.0
	for _, v := range equity {
		if v > peak {
			peak = v
		}
		if peak > 0 {
			dd := (peak - v) / peak * 100
			if dd > maxDD {
				maxDD = dd
			}
		}
	}
	return maxDD
}

// RunGridResult runs the full strategy simulation (including protection) and
// maps its metrics to the backtest.Result shape used by web/API clients.
func RunGridResult(candles []exchange.Kline, cfg SimConfig) (Result, error) {
	sim, err := RunGrid(candles, cfg)
	if err != nil {
		return Result{}, err
	}
	res := Result{
		RoundTrips: sim.Sells,
		Wins:       sim.WinningSells,
		WinRate: func() float64 {
			if sim.Sells > 0 {
				return float64(sim.WinningSells) / float64(sim.Sells) * 100
			}
			return 0
		}(),
		RealizedPnL:       sim.Realized,
		FinalEquity:       sim.NetWorthEnd,
		NetWorthEnd:       sim.NetWorthEnd,
		Profit:            sim.Profit,
		Fees:              sim.Fees,
		MaxDrawdownPct:    sim.MaxDrawdownPct,
		ProtectionShifts:  sim.ProtectionShifts,
		ProtectionPauses:  sim.ProtectionPauses,
		ProtectionResumes: sim.ProtectionResumes,
	}
	if sim.Sells > 0 {
		res.AvgPerTrip = sim.Realized / float64(sim.Sells)
	}
	// Absolute max drawdown in quote currency from the equity curve.
	peak := 0.0
	for _, v := range sim.Equity {
		if v > peak {
			peak = v
		}
		if dd := peak - v; dd > res.MaxDrawdown {
			res.MaxDrawdown = dd
		}
	}
	return res, nil
}
