// Package automation implements declarative regime/risk rules that can pause,
// recenter, stop, halt or switch bots based on market stats/forecast.
package automation

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/manager"
)

// MarketSnapshot is the causal market view used to evaluate rules.
type MarketSnapshot struct {
	Symbol     string  `json:"symbol"`
	Price      float64 `json:"price"`
	ATR        float64 `json:"atr"`
	Volatility float64 `json:"volatility"`
	TrendPct   float64 `json:"trendPct"`
	RangePct   float64 `json:"rangePct"`
	Regime     string  `json:"regime"`
}

// SnapshotFunc returns the latest causal snapshot for a symbol.
type SnapshotFunc func(ctx context.Context, symbol string) (MarketSnapshot, error)

// Rule describes one automation trigger and action.
type Rule struct {
	ID              string         `json:"id"`
	Enabled         *bool          `json:"enabled,omitempty"`
	Name            string         `json:"name,omitempty"`
	Symbol          string         `json:"symbol,omitempty"` // "" or "*" = all configured symbols
	Strategy        string         `json:"strategy,omitempty"`
	Regime          string         `json:"regime,omitempty"` // low_vol/high_vol/trend_up/trend_down/trend/range
	MinATR          float64        `json:"minAtr,omitempty"`
	MaxATR          float64        `json:"maxAtr,omitempty"`
	MinAbsTrendPct  float64        `json:"minAbsTrendPct,omitempty"`
	MaxAbsTrendPct  float64        `json:"maxAbsTrendPct,omitempty"`
	MaxVolatility   float64        `json:"maxVolatility,omitempty"`
	Action          string         `json:"action"` // stop_bots, pause_bots, recenter_grid, halt, switch_strategy
	TargetStrategy  string         `json:"targetStrategy,omitempty"`
	TargetParams    map[string]any `json:"targetParams,omitempty"`
	CooldownSeconds int            `json:"cooldownSeconds,omitempty"`
	DryRun          bool           `json:"dryRun,omitempty"`
}

// Result is an audit record of one rule evaluation action.
type Result struct {
	Time    time.Time `json:"time"`
	RuleID  string    `json:"ruleId"`
	Symbol  string    `json:"symbol"`
	Action  string    `json:"action"`
	Matched bool      `json:"matched"`
	DryRun  bool      `json:"dryRun,omitempty"`
	Detail  string    `json:"detail"`
	OK      bool      `json:"ok"`
}

// Engine evaluates automation rules against live market snapshots.
type Engine struct {
	mgr      *manager.Manager
	snapshot SnapshotFunc
	audit    func(actor, action, detail string, ts time.Time)
	events   func(eventType string, data map[string]any)

	mu        sync.Mutex
	rules     []Rule
	results   []Result
	lastFired map[string]time.Time
	now       func() time.Time
}

func NewEngine(mgr *manager.Manager, snapshot SnapshotFunc) *Engine {
	return &Engine{mgr: mgr, snapshot: snapshot, lastFired: map[string]time.Time{}, now: time.Now}
}

func (e *Engine) SetSinks(audit func(actor, action, detail string, ts time.Time), events func(string, map[string]any)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.audit, e.events = audit, events
}

func (e *Engine) SetRules(rules []Rule) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rules = append([]Rule(nil), rules...)
}

func (e *Engine) Rules() []Rule {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Rule, len(e.rules))
	copy(out, e.rules)
	return out
}

func (e *Engine) Results(limit int) []Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.results)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Result, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, e.results[i])
	}
	return out
}

func ruleEnabled(r Rule) bool { return r.Enabled == nil || *r.Enabled }

func regimeMatches(want, got string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" || want == "*" {
		return true
	}
	got = strings.ToLower(got)
	switch want {
	case "trend":
		return got == "trend_up" || got == "trend_down"
	case "volatile":
		return got == "high_vol"
	default:
		return want == got
	}
}

func (e *Engine) conditionMatches(r Rule, s MarketSnapshot) bool {
	if !regimeMatches(r.Regime, s.Regime) {
		return false
	}
	if r.MinATR > 0 && s.ATR < r.MinATR {
		return false
	}
	if r.MaxATR > 0 && s.ATR > r.MaxATR {
		return false
	}
	if r.MinAbsTrendPct > 0 && math.Abs(s.TrendPct) < r.MinAbsTrendPct {
		return false
	}
	if r.MaxAbsTrendPct > 0 && math.Abs(s.TrendPct) > r.MaxAbsTrendPct {
		return false
	}
	if r.MaxVolatility > 0 && s.Volatility > r.MaxVolatility {
		return false
	}
	return true
}

// Evaluate runs all enabled rules once and returns the produced results.
func (e *Engine) Evaluate(ctx context.Context) []Result {
	e.mu.Lock()
	rules := append([]Rule(nil), e.rules...)
	e.mu.Unlock()
	var out []Result
	bots := e.mgr.List()
	symbolSet := map[string]bool{}
	for _, sym := range e.mgr.Symbols() {
		symbolSet[sym] = true
	}
	for _, b := range bots {
		symbolSet[b.Symbol] = true
	}
	for _, rule := range rules {
		if !ruleEnabled(rule) {
			continue
		}
		symbols := make([]string, 0)
		if rule.Symbol != "" && rule.Symbol != "*" {
			symbols = append(symbols, strings.ToUpper(rule.Symbol))
		} else {
			for sym := range symbolSet {
				symbols = append(symbols, sym)
			}
		}
		for _, symbol := range symbols {
			if rule.Symbol == "" || rule.Symbol == "*" {
				// wildcard: only evaluate symbols that currently have matching bots or configured symbols
			}
			snap, err := e.snapshot(ctx, symbol)
			if err != nil {
				continue
			}
			if !e.conditionMatches(rule, snap) {
				continue
			}
			key := rule.ID + "|" + symbol + "|" + rule.Action
			e.mu.Lock()
			now := e.now()
			if cd := time.Duration(rule.CooldownSeconds) * time.Second; cd > 0 {
				if last, ok := e.lastFired[key]; ok && now.Sub(last) < cd {
					e.mu.Unlock()
					continue
				}
			}
			e.lastFired[key] = now
			e.mu.Unlock()
			res := Result{Time: now, RuleID: rule.ID, Symbol: symbol, Action: rule.Action, Matched: true, DryRun: rule.DryRun}
			res.Detail, res.OK = e.execute(ctx, rule, symbol, snap, bots)
			out = append(out, res)
			e.mu.Lock()
			e.results = append(e.results, res)
			if len(e.results) > 200 {
				e.results = e.results[len(e.results)-200:]
			}
			audit, events := e.audit, e.events
			e.mu.Unlock()
			if audit != nil {
				audit("automation", "automation."+rule.Action, fmt.Sprintf("rule=%s symbol=%s ok=%v %s", rule.ID, symbol, res.OK, res.Detail), now)
			}
			if events != nil {
				events("automation.action", map[string]any{"ruleId": rule.ID, "symbol": symbol, "action": rule.Action, "ok": res.OK, "detail": res.Detail})
			}
		}
	}
	return out
}

func (e *Engine) execute(ctx context.Context, rule Rule, symbol string, snap MarketSnapshot, bots []manager.Record) (string, bool) {
	var targets []manager.Record
	for _, b := range bots {
		if b.Symbol != symbol {
			continue
		}
		if rule.Strategy != "" && b.Strategy != rule.Strategy {
			continue
		}
		targets = append(targets, b)
	}
	action := strings.ToLower(strings.TrimSpace(rule.Action))
	if action == "pause_bots" {
		action = "stop_bots"
	}
	if rule.DryRun {
		return fmt.Sprintf("dry-run: %d matching bot(s) for action %s (regime=%s atr=%.4f trend=%.2f%%)", len(targets), action, snap.Regime, snap.ATR, snap.TrendPct), true
	}
	switch action {
	case "stop_bots":
		if len(targets) == 0 {
			return "no matching bots", true
		}
		var ids []string
		for _, b := range targets {
			if err := e.mgr.Stop(ctx, b.ID); err != nil {
				return fmt.Sprintf("stop %s: %v", b.ID, err), false
			}
			ids = append(ids, b.ID)
		}
		return "stopped " + strings.Join(ids, ","), true
	case "recenter_grid":
		var ids []string
		for _, b := range targets {
			if b.Strategy != "grid" && b.Strategy != "grid_guarded" {
				continue
			}
			if err := e.mgr.Recenter(ctx, b.ID); err != nil {
				return fmt.Sprintf("recenter %s: %v", b.ID, err), false
			}
			ids = append(ids, b.ID)
		}
		if len(ids) == 0 {
			return "no grid bots to recenter", true
		}
		return "recentered " + strings.Join(ids, ","), true
	case "halt":
		e.mgr.HaltWithReason("automation_rule", fmt.Sprintf("rule %s matched %s (regime=%s atr=%.4f trend=%.2f%%)", rule.ID, symbol, snap.Regime, snap.ATR, snap.TrendPct), "automation", map[string]any{
			"ruleId": rule.ID, "symbol": symbol, "regime": snap.Regime, "atr": snap.ATR, "trendPct": snap.TrendPct,
		})
		return "trading halted by automation rule", true
	case "switch_strategy":
		if rule.TargetStrategy == "" {
			return "switch_strategy requires targetStrategy", false
		}
		if len(targets) == 0 {
			return "no matching bots to switch", true
		}
		var switched []string
		for _, b := range targets {
			price := b.Bot.MarketPrice()
			if price <= 0 {
				price = snap.Price
			}
			interval := b.Interval
			if interval <= 0 {
				interval = 15 * time.Second
			}
			params := map[string]any{}
			for k, v := range rule.TargetParams {
				params[k] = v
			}
			if err := e.mgr.Stop(ctx, b.ID); err != nil {
				return fmt.Sprintf("switch stop %s: %v", b.ID, err), false
			}
			id, err := e.mgr.Start(ctx, manager.StartRequest{
				Symbol: symbol, Strategy: rule.TargetStrategy, Params: params,
				BudgetQuote: b.BudgetQuote, BudgetBase: b.BudgetBase,
				Interval: interval, StartPrice: price,
			})
			if err != nil {
				return fmt.Sprintf("switch start %s: %v", rule.TargetStrategy, err), false
			}
			switched = append(switched, id+"="+rule.TargetStrategy)
		}
		return "switched " + strings.Join(switched, ","), true
	default:
		return fmt.Sprintf("unknown action %q", rule.Action), false
	}
}

// Start evaluates rules periodically until ctx is cancelled.
func (e *Engine) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.Evaluate(ctx)
		}
	}
}
