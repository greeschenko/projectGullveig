// Package analytics computes portfolio performance over a time period from
// persisted trades and bot/run metadata.
package analytics

import (
	"sort"
	"time"

	"greeschenko/projectGullveig/internal/store"
)

// RunStats aggregates one bot run for the requested period.
type RunStats struct {
	RunID             string    `json:"runId"`
	BotID             string    `json:"botId"`
	Symbol            string    `json:"symbol"`
	Strategy          string    `json:"strategy"`
	Trades            int       `json:"trades"`
	Buys              int       `json:"buys"`
	Sells             int       `json:"sells"`
	Winners           int       `json:"winners"`
	Losers            int       `json:"losers"`
	WinRate           float64   `json:"winRate"`
	Fees              float64   `json:"fees"`
	Volume            float64   `json:"volume"`
	RealizedGross     float64   `json:"realizedGross"`
	RealizedNet       float64   `json:"realizedNet"`
	AvgHoldingSeconds float64   `json:"avgHoldingSeconds"`
	FirstTrade        time.Time `json:"firstTrade,omitempty"`
	LastTrade         time.Time `json:"lastTrade,omitempty"`
}

// Aggregate groups by strategy or symbol.
type Aggregate struct {
	Key               string  `json:"key"`
	Trades            int     `json:"trades"`
	Buys              int     `json:"buys"`
	Sells             int     `json:"sells"`
	Winners           int     `json:"winners"`
	Losers            int     `json:"losers"`
	WinRate           float64 `json:"winRate"`
	Fees              float64 `json:"fees"`
	Volume            float64 `json:"volume"`
	RealizedGross     float64 `json:"realizedGross"`
	RealizedNet       float64 `json:"realizedNet"`
	AvgHoldingSeconds float64 `json:"avgHoldingSeconds"`
}

// Report is the portfolio analytics response for a period.
type Report struct {
	Period     string      `json:"period"`
	From       time.Time   `json:"from,omitempty"`
	To         time.Time   `json:"to"`
	Totals     Aggregate   `json:"totals"`
	ByStrategy []Aggregate `json:"byStrategy"`
	BySymbol   []Aggregate `json:"bySymbol"`
	Runs       []RunStats  `json:"runs"`
	Invariant  string      `json:"invariant,omitempty"`
}

type lot struct {
	ts  time.Time
	qty float64
	run string
}

// Compute builds a period report. Trades are processed chronologically with
// average-cost realized PnL; holding time is FIFO-weighted.
func Compute(trades []store.TradeRecord, runs []store.BotRecord, period string, from, to time.Time) Report {
	if to.IsZero() {
		to = time.Now().UTC()
	}
	meta := map[string]store.BotRecord{}
	for _, r := range runs {
		if r.RunID != "" {
			meta[r.RunID] = r
		}
		meta[r.ID] = r
	}
	ordered := append([]store.TradeRecord(nil), trades...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].TS.Equal(ordered[j].TS) {
			return ordered[i].ID < ordered[j].ID
		}
		return ordered[i].TS.Before(ordered[j].TS)
	})
	type acc struct {
		qty, avg, holdWeighted, holdQty float64
		stats                           RunStats
		lots                            []lot
	}
	accs := map[string]*acc{}
	var order []string
	for _, tr := range ordered {
		if !from.IsZero() && tr.TS.Before(from) {
			continue
		}
		if !to.IsZero() && tr.TS.After(to) {
			continue
		}
		key := tr.RunID
		if key == "" {
			key = tr.BotID
		}
		a := accs[key]
		if a == nil {
			a = &acc{}
			m := meta[key]
			if m.ID == "" {
				m = meta[tr.BotID]
			}
			sym := m.Symbol
			if sym == "" {
				sym = tr.Symbol
			}
			a.stats = RunStats{RunID: key, BotID: m.ID, Symbol: sym, Strategy: m.Strategy}
			if a.stats.BotID == "" {
				a.stats.BotID = tr.BotID
			}
			accs[key] = a
			order = append(order, key)
		}
		s := &a.stats
		s.Trades++
		s.Fees += tr.Fee
		s.Volume += tr.Price * tr.Qty
		if s.FirstTrade.IsZero() {
			s.FirstTrade = tr.TS
		}
		s.LastTrade = tr.TS
		isBuy := tr.Side == "BUY" || tr.Side == "buy"
		if isBuy {
			s.Buys++
			newQty := a.qty + tr.Qty
			if newQty > 0 {
				a.avg = (a.avg*a.qty + tr.Price*tr.Qty) / newQty
			}
			a.qty = newQty
			a.lots = append(a.lots, lot{ts: tr.TS, qty: tr.Qty, run: key})
		} else {
			s.Sells++
			closeQty := tr.Qty
			if closeQty > a.qty {
				closeQty = a.qty
			}
			realized := (tr.Price - a.avg) * closeQty
			s.RealizedGross += realized
			if realized > 0 {
				s.Winners++
			} else if realized < 0 {
				s.Losers++
			}
			a.qty -= closeQty
			if a.qty <= 1e-12 {
				a.qty = 0
				a.avg = 0
			}
			// FIFO holding time.
			rem := tr.Qty
			for rem > 1e-12 && len(a.lots) > 0 {
				l := &a.lots[0]
				take := l.qty
				if take > rem {
					take = rem
				}
				if !tr.TS.Before(l.ts) {
					a.holdWeighted += tr.TS.Sub(l.ts).Seconds() * take
					a.holdQty += take
				}
				l.qty -= take
				rem -= take
				if l.qty <= 1e-12 {
					a.lots = a.lots[1:]
				}
			}
		}
	}
	rep := Report{Period: period, From: from, To: to, Invariant: "realizedNet = realizedGross - fees; total PnL = realizedGross + unrealized - fees"}
	sort.Strings(order)
	byStrat := map[string]*Aggregate{}
	bySym := map[string]*Aggregate{}
	add := func(m map[string]*Aggregate, key string, s RunStats) {
		a := m[key]
		if a == nil {
			a = &Aggregate{Key: key}
			m[key] = a
		}
		a.Trades += s.Trades
		a.Buys += s.Buys
		a.Sells += s.Sells
		a.Winners += s.Winners
		a.Losers += s.Losers
		a.Fees += s.Fees
		a.Volume += s.Volume
		a.RealizedGross += s.RealizedGross
	}
	tot := &Aggregate{Key: "total"}
	for _, key := range order {
		s := accs[key].stats
		s.RealizedNet = s.RealizedGross - s.Fees
		if s.Sells > 0 {
			s.WinRate = float64(s.Winners) / float64(s.Sells) * 100
		}
		if accs[key].holdQty > 0 {
			s.AvgHoldingSeconds = accs[key].holdWeighted / accs[key].holdQty
		}
		rep.Runs = append(rep.Runs, s)
		tot.Trades += s.Trades
		tot.Buys += s.Buys
		tot.Sells += s.Sells
		tot.Winners += s.Winners
		tot.Losers += s.Losers
		tot.Fees += s.Fees
		tot.Volume += s.Volume
		tot.RealizedGross += s.RealizedGross
		add(byStrat, s.Strategy, s)
		add(bySym, s.Symbol, s)
	}
	if tot.Sells > 0 {
		tot.WinRate = float64(tot.Winners) / float64(tot.Sells) * 100
	}
	tot.RealizedNet = tot.RealizedGross - tot.Fees
	rep.Totals = *tot
	for _, m := range []map[string]*Aggregate{byStrat, bySym} {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			a := m[k]
			if a.Sells > 0 {
				a.WinRate = float64(a.Winners) / float64(a.Sells) * 100
			}
			a.RealizedNet = a.RealizedGross - a.Fees
		}
	}
	keys := make([]string, 0, len(byStrat))
	for k := range byStrat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rep.ByStrategy = append(rep.ByStrategy, *byStrat[k])
	}
	keys = keys[:0]
	for k := range bySym {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rep.BySymbol = append(rep.BySymbol, *bySym[k])
	}
	return rep
}
