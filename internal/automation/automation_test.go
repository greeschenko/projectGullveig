package automation

import (
	"context"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

type noopBroker struct{}

func (noopBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "o", nil
}
func (noopBroker) Cancel(context.Context, string) error { return nil }
func (noopBroker) Filters() exchange.SymbolFilters      { return exchange.SymbolFilters{} }

type noopStrat struct{}

func (noopStrat) Name() string { return "grid" }
func (noopStrat) Init(context.Context, strategy.Market, map[string]any, *wallet.Ledger) error {
	return nil
}
func (noopStrat) OnTick(context.Context, strategy.Market) error { return nil }
func (noopStrat) OnFill(context.Context, strategy.Fill) error   { return nil }
func (noopStrat) State() any                                    { return nil }

func TestAutomationRuleStopsBotsAndCooldown(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return noopStrat{}, nil },
	)
	mgr.SetSymbols([]string{"ETHUSDT"})
	if _, err := mgr.Start(context.Background(), manager.StartRequest{Symbol: "ETHUSDT", Strategy: "grid", BudgetQuote: 100, Interval: time.Hour, StartPrice: 2000}); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(mgr, func(_ context.Context, symbol string) (MarketSnapshot, error) {
		return MarketSnapshot{Symbol: symbol, Price: 2000, ATR: 5, Volatility: 0.1, TrendPct: 0.2, Regime: "low_vol"}, nil
	})
	rules := []Rule{{ID: "lowvol-stop", Regime: "low_vol", MaxATR: 10, Action: "stop_bots", CooldownSeconds: 60}}
	eng.SetRules(rules)
	res := eng.Evaluate(context.Background())
	if len(res) != 1 || !res[0].OK || res[0].RuleID != "lowvol-stop" {
		t.Fatalf("results = %+v", res)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("expected bot stopped, bots=%d", len(mgr.List()))
	}
	// cooldown suppresses immediate repeat
	if got := eng.Evaluate(context.Background()); len(got) != 0 {
		t.Fatalf("expected cooldown suppression, got %+v", got)
	}
	if got := eng.Results(10); len(got) != 1 {
		t.Fatalf("stored results = %+v", got)
	}
}

func TestAutomationDryRunHalt(t *testing.T) {
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return noopStrat{}, nil },
	)
	mgr.SetSymbols([]string{"ETHUSDT"})
	eng := NewEngine(mgr, func(_ context.Context, symbol string) (MarketSnapshot, error) {
		return MarketSnapshot{Symbol: symbol, ATR: 50, Regime: "high_vol"}, nil
	})
	eng.SetRules([]Rule{{ID: "vol-halt", Regime: "high_vol", Action: "halt", DryRun: true}})
	res := eng.Evaluate(context.Background())
	if len(res) != 1 || !res[0].DryRun {
		t.Fatalf("dry-run result = %+v", res)
	}
	if mgr.Halted() {
		t.Fatal("dry run must not halt trading")
	}
	eng.SetRules([]Rule{{ID: "vol-halt", Regime: "high_vol", Action: "halt"}})
	eng.lastFired = map[string]time.Time{}
	res = eng.Evaluate(context.Background())
	if len(res) != 1 || !res[0].OK || !mgr.Halted() || mgr.HaltStatus().Reason != "automation_rule" {
		t.Fatalf("halt result=%+v halt=%+v", res, mgr.HaltStatus())
	}
}
