package persist

import (
	"time"

	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/store"
)

// Adapter implements manager.Persistence on top of store.Store.
type Adapter struct {
	S *store.Store
}

func New(s *store.Store) *Adapter { return &Adapter{S: s} }

func (a *Adapter) SaveBot(id, symbol, strategyName, paramsJSON, status, mode string, budgetQuote, budgetBase float64, createdAt time.Time) error {
	return a.S.SaveBot(store.BotRecord{
		ID: id, Symbol: symbol, Strategy: strategyName, ParamsJSON: paramsJSON,
		Status: status, Mode: mode, BudgetQuote: budgetQuote, BudgetBase: budgetBase, CreatedAt: createdAt,
	})
}

func (a *Adapter) DeleteBot(id string) error { return a.S.DeleteBot(id) }

func (a *Adapter) SaveTrade(botID, symbol, side string, price, qty, fee float64, orderID string, ts time.Time) error {
	return a.S.SaveTrade(store.TradeRecord{
		BotID: botID, Symbol: symbol, Side: side, Price: price, Qty: qty, Fee: fee, OrderID: orderID, TS: ts,
	})
}

func (a *Adapter) SaveEquity(botID string, ts time.Time, netWorth, realized, unrealized, drawdown float64) error {
	return a.S.SaveEquity(store.EquityRecord{
		BotID: botID, TS: ts, NetWorth: netWorth, Realized: realized, Unrealized: unrealized, Drawdown: drawdown,
	})
}

func (a *Adapter) Audit(actor, action, detail string, ts time.Time) error {
	return a.S.RecordAudit(actor, action, detail, ts)
}

var _ manager.Persistence = (*Adapter)(nil)
