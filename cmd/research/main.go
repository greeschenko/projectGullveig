package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/pairs"
)

// simCtx carries causal (trailing) context for a window.
type simCtx struct {
	firstClose float64
	fee        float64
	ctxTrend   float64 // trend of PRIOR bars only (no lookahead)
	ctxATR     float64 // ATR of PRIOR bars only
	gs         int
	amt        float64
	bq, bb     float64
}

type runner struct {
	name  string
	fee   float64
	gated bool
	fn    func(w []exchange.Kline, c simCtx) (backtest.SimResult, bool, error)
}

type agg struct {
	name   string
	profit float64
	alpha  float64
	traded int
	wins   int
	skips  int
	maxDD  float64
	fills  int
}

func closes(ks []exchange.Kline) []float64 {
	out := make([]float64, len(ks))
	for i, k := range ks {
		out[i] = k.Close
	}
	return out
}

func runGrid(w []exchange.Kline, c simCtx, priceRange float64) (backtest.SimResult, bool, error) {
	res, err := backtest.RunGrid(w, backtest.SimConfig{
		GridSize: c.gs, TradeAmount: c.amt, FeeRate: c.fee,
		BudgetQuote: c.bq, BudgetBase: c.bb, PriceRange: priceRange,
	})
	return res, false, err
}

func fixedRunners() []runner {
	mk := func(name string, fee, step float64) runner {
		return runner{name: name, fee: fee, fn: func(w []exchange.Kline, c simCtx) (backtest.SimResult, bool, error) {
			return runGrid(w, c, step*float64(c.gs))
		}}
	}
	return []runner{
		mk("grid_step5", 0.001, 5),
		mk("grid_step5_maker", 0.00075, 5),
		mk("grid_step8", 0.001, 8),
	}
}

func adaptiveRunners() []runner {
	mk := func(name string, fee float64) runner {
		return runner{name: name, fee: fee, fn: func(w []exchange.Kline, c simCtx) (backtest.SimResult, bool, error) {
			pr, _ := market.SuggestGrid(c.firstClose, c.ctxATR, c.fee, c.gs)
			return runGrid(w, c, pr)
		}}
	}
	return []runner{mk("adaptive", 0.001), mk("adaptive_maker", 0.00075)}
}

// gateRunner: mode "regime" skips when |ctxTrend| too large; "uptrend" skips
// when ctxTrend < -0.5. Both require ctxATR >= break-even. Uses only prior data.
func gateRunner(name, mode string, fee, step, maxAbsTrend float64, useAdaptive bool) runner {
	return runner{name: name, fee: fee, gated: true, fn: func(w []exchange.Kline, c simCtx) (backtest.SimResult, bool, error) {
		be := market.BreakEvenStep(c.firstClose, c.fee)
		if c.ctxATR < be*1.05 {
			return backtest.SimResult{}, true, nil
		}
		if mode == "regime" && math.Abs(c.ctxTrend) > maxAbsTrend {
			return backtest.SimResult{}, true, nil
		}
		if mode == "uptrend" && c.ctxTrend < -0.5 {
			return backtest.SimResult{}, true, nil
		}
		pr := step * float64(c.gs)
		if useAdaptive {
			pr, _ = market.SuggestGrid(c.firstClose, c.ctxATR, c.fee, c.gs)
		}
		return runGrid(w, c, pr)
	}}
}

func allRunners() []runner {
	r := fixedRunners()
	r = append(r, adaptiveRunners()...)
	r = append(r,
		gateRunner("regime_step5", "regime", 0.001, 5, 1.5, false),
		gateRunner("regime_adapt", "regime", 0.001, 5, 1.5, true),
		gateRunner("uptrend_step5", "uptrend", 0.001, 5, 0, false),
		gateRunner("uptrend_step8", "uptrend", 0.001, 8, 0, false),
		gateRunner("uptrend_step10_maker", "uptrend", 0.00075, 10, 0, false),
		gateRunner("uptrend_step8_maker", "uptrend", 0.00075, 8, 0, false),
		gateRunner("uptrend_step12_maker", "uptrend", 0.00075, 12, 0, false),
		gateRunner("uptrend_adapt_maker", "uptrend", 0.00075, 5, 0, true),
	)
	return r
}

func fetchHistory(endpoint, symbol, interval string, total int) ([]exchange.Kline, error) {
	var all []exchange.Kline
	endTime := time.Now().UnixMilli()
	for len(all) < total {
		url := fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=%s&limit=1000&endTime=%d", endpoint, symbol, interval, endTime)
		resp, err := http.Get(url)
		if err != nil {
			return nil, err
		}
		var raw [][]json.RawMessage
		err = json.NewDecoder(resp.Body).Decode(&raw)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			break
		}
		chunk := make([]exchange.Kline, 0, len(raw))
		for _, k := range raw {
			if len(k) < 6 {
				continue
			}
			ot, _ := strconv.ParseInt(strings.Trim(string(k[0]), `"`), 10, 64)
			open, _ := strconv.ParseFloat(strings.Trim(string(k[1]), `"`), 64)
			high, _ := strconv.ParseFloat(strings.Trim(string(k[2]), `"`), 64)
			low, _ := strconv.ParseFloat(strings.Trim(string(k[3]), `"`), 64)
			cl, _ := strconv.ParseFloat(strings.Trim(string(k[4]), `"`), 64)
			vol, _ := strconv.ParseFloat(strings.Trim(string(k[5]), `"`), 64)
			chunk = append(chunk, exchange.Kline{
				OpenTime: time.UnixMilli(ot), Open: open, High: high, Low: low, Close: cl, Volume: vol,
			})
		}
		all = append(chunk, all...)
		endTime = time.UnixMilli(func() int64 {
			v, _ := strconv.ParseInt(strings.Trim(string(raw[0][0]), `"`), 10, 64)
			return v
		}()).Add(-time.Millisecond).UnixMilli()
		if len(chunk) < 1000 {
			break
		}
	}
	if len(all) > total {
		all = all[len(all)-total:]
	}
	return all, nil
}

func sizeAmount(price float64, gridSize int, bq, configured float64) float64 {
	amt := (bq * 0.5) / (price * float64(gridSize))
	amt = math.Floor(amt*1e6) / 1e6
	if amt <= 0 {
		return configured
	}
	if amt > configured {
		amt = configured
	}
	return amt
}

func main() {
	endpoint := flag.String("endpoint", "https://api.binance.com", "public kline endpoint")
	symbolsFlag := flag.String("symbols", "ETHUSDT,BTCUSDT", "comma-separated symbols")
	interval := flag.String("interval", "1h", "kline interval")
	limit := flag.Int("limit", 6000, "total klines per symbol")
	window := flag.Int("window", 200, "window size (bars)")
	gridSize := flag.Int("grid", 20, "grid steps")
	maxAmount := flag.Float64("amount", 0.01, "max base qty per order")
	budgetQuote := flag.Float64("bq", 1000, "quote budget")
	budgetBase := flag.Float64("bb", 0.5, "base budget")
	runPairs := flag.Bool("pairs", true, "run pairs/stat-arb on first two symbols")
	pairLookback := flag.Int("plook", 100, "pairs lookback")
	entryZ := flag.Float64("entryZ", 2.0, "pairs entry z")
	exitZ := flag.Float64("exitZ", 0.3, "pairs exit z")
	stopZ := flag.Float64("stopZ", 4.0, "pairs stop z")
	pairFee := flag.Float64("pfee", 0.0005, "pairs per-leg fee")
	pairCap := flag.Float64("pcap", 1000, "pairs capital")
	flag.Parse()

	series := map[string][]exchange.Kline{}
	runners := allRunners()
	aggs := map[string]*agg{}
	for _, r := range runners {
		aggs[r.name] = &agg{name: r.name}
	}

	fmt.Printf("Research (causal gating) endpoint=%s interval=%s limit=%d window=%d grid=%d\n", *endpoint, *interval, *limit, *window, *gridSize)

	for _, sym := range strings.Split(*symbolsFlag, ",") {
		sym = strings.TrimSpace(sym)
		if sym == "" {
			continue
		}
		ks, err := fetchHistory(*endpoint, sym, *interval, *limit)
		if err != nil {
			fmt.Printf("  %s: fetch error: %v\n", sym, err)
			continue
		}
		if len(ks) < *window+2 {
			fmt.Printf("  %s: only %d bars\n", sym, len(ks))
			continue
		}
		series[sym] = ks
		first, last := ks[0].Close, ks[len(ks)-1].Close
		amt := sizeAmount(last, *gridSize, *budgetQuote, *maxAmount)
		fmt.Printf("\n%s: %d bars  %.4f -> %.4f (%+.2f%%)  amount=%.6f\n", sym, len(ks), first, last, (last-first)/first*100, amt)

		winIdx := 0
		for start := 0; start+*window <= len(ks); start += *window {
			winIdx++
			w := ks[start : start+*window]
			c := simCtx{firstClose: w[0].Close, gs: *gridSize, amt: amt, bq: *budgetQuote, bb: *budgetBase}
			// causal context: PRIOR bars only
			ctxStart := start - *window
			if ctxStart < 0 {
				ctxStart = 0
			}
			ctx := ks[ctxStart:start]
			if len(ctx) >= 30 {
				c.ctxTrend = market.TrendPct(closes(ctx))
				c.ctxATR = market.ATR(ctx, 14)
			}

			for _, r := range runners {
				c.fee = r.fee
				res, skip, runErr := r.fn(w, c)
				a := aggs[r.name]
				if runErr != nil {
					continue
				}
				if skip {
					a.skips++
					continue
				}
				a.traded++
				a.profit += res.Profit
				if res.Profit > 0 {
					a.wins++
				}
				holdProfit := *budgetBase * (w[len(w)-1].Close - w[0].Close)
				a.alpha += res.Profit - holdProfit
				a.fills += res.Fills
				if res.MaxDrawdownPct > a.maxDD {
					a.maxDD = res.MaxDrawdownPct
				}
				if r.name == "uptrend_step10_maker" || r.name == "regime_adapt" || r.name == "grid_step5" {
					fmt.Printf("  [%s w%d] ctxTrend%+.2f%% ctxATR%.2f  %-20s profit=%+.4f fills=%d\n", sym, winIdx, c.ctxTrend, c.ctxATR, r.name, res.Profit, res.Fills)
				}
			}
		}
	}

	list := make([]*agg, 0, len(aggs))
	for _, a := range aggs {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].alpha > list[j].alpha })

	fmt.Println("\n=== LEADERBOARD (causal gating; sorted by alpha) ===")
	fmt.Printf("%-22s %12s %12s %8s %8s %8s\n", "method", "profit", "alpha", "win%", "traded", "skip")
	for _, a := range list {
		winPct := 0.0
		if a.traded > 0 {
			winPct = float64(a.wins) / float64(a.traded) * 100
		}
		fmt.Printf("%-22s %12.4f %12.4f %7.1f%% %8d %8d\n", a.name, a.profit, a.alpha, winPct, a.traded, a.skips)
	}

	if *runPairs {
		var names []string
		for _, s := range strings.Split(*symbolsFlag, ",") {
			s = strings.TrimSpace(s)
			if _, ok := series[s]; ok {
				names = append(names, s)
			}
		}
		if len(names) >= 2 {
			pa, pb := alignSeries(series[names[0]], series[names[1]])
			if len(pa) > *pairLookback+2 {
				res := pairs.Run(pa, pb, pairs.Params{
					Lookback: *pairLookback, EntryZ: *entryZ, ExitZ: *exitZ, StopZ: *stopZ,
					FeeRate: *pairFee, Capital: *pairCap, PeriodsPerYear: 24 * 365,
				})
				fmt.Printf("\n=== PAIRS %s/%s (market-neutral sim, shorting assumed) ===\n", names[0], names[1])
				fmt.Printf("bars=%d return=%.2f%% sharpe=%.2f maxDD=%.2f%% trades=%d win=%.1f%% fees=%.2f\n",
					len(pa), res.ReturnPct, res.Sharpe, res.MaxDrawdownPct, res.Trades, res.WinRate, res.Fees)
			}
		}
	}
}

func alignSeries(a, b []exchange.Kline) ([]float64, []float64) {
	mb := make(map[int64]float64, len(b))
	for _, k := range b {
		mb[k.OpenTime.UnixMilli()] = k.Close
	}
	type pr struct {
		ts int64
		a  float64
		b  float64
	}
	var ps []pr
	for _, k := range a {
		ts := k.OpenTime.UnixMilli()
		if v, ok := mb[ts]; ok {
			ps = append(ps, pr{ts, k.Close, v})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].ts < ps[j].ts })
	pa := make([]float64, len(ps))
	pb := make([]float64, len(ps))
	for i, x := range ps {
		pa[i] = x.a
		pb[i] = x.b
	}
	return pa, pb
}
