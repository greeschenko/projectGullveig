package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/store"
	"greeschenko/projectGullveig/internal/strategy"
)

// Observability data sources attached by the daemon (all optional).
type (
	AuditFunc           func(limit int) ([]store.AuditRecord, error)
	TradesFunc          func(botID string, limit int) ([]store.TradeRecord, error)
	DecisionsFunc       func(limit int) ([]store.DecisionRecord, error)
	EquityTotalsFunc    func(limit int) ([]store.EquityTotal, error)
	LogFunc             func(lines int) ([]string, error)
	ForecastFunc        func(ctx context.Context, symbol, interval string) (forecast.Forecast, error)
	NewsFunc            func(ctx context.Context, symbol string, windowHours int) (news.Summary, error)
	ReconcileStatusFunc func() observability.ReconcileStatus
	AlertsFunc          func(limit int) []observability.Alert
	ForwardFunc         func() []observability.ForwardRun
	AgentActionsFunc    func(decisionID int64, limit int) ([]store.AgentAction, error)
)

// SetAudit attaches an audit-log source.
func (s *Server) SetAudit(f AuditFunc) { s.audit = f }

// SetTrades attaches a trades source.
func (s *Server) SetTrades(f TradesFunc) { s.trades = f }

// SetDecisions attaches an agent decisions source.
func (s *Server) SetDecisions(f DecisionsFunc) { s.decisions = f }

// SetEquityTotals attaches an aggregated equity-history source.
func (s *Server) SetEquityTotals(f EquityTotalsFunc) { s.equityTotals = f }

// SetLogs attaches a log tail source.
func (s *Server) SetLogs(f LogFunc) { s.logs = f }

// SetForecast attaches a forecast source.
func (s *Server) SetForecast(f ForecastFunc) { s.forecastFn = f }

// SetNews attaches a news sentiment source.
func (s *Server) SetNews(f NewsFunc) { s.newsFn = f }

// SetReconcileStatus attaches a latest-reconcile source.
func (s *Server) SetReconcileStatus(f ReconcileStatusFunc) { s.reconcileStatus = f }

// SetAlerts attaches an alerts source.
func (s *Server) SetAlerts(f AlertsFunc) { s.alerts = f }

// SetForward attaches a forward-run summary source.
func (s *Server) SetForward(f ForwardFunc) { s.forward = f }

// SetAgentActions attaches an agent tool-invocation source.
func (s *Server) SetAgentActions(f AgentActionsFunc) { s.agentActions = f }

type statusData struct {
	Risk         manager.RiskStatus
	Reconcile    observability.ReconcileStatus
	HasReconcile bool
	Alerts       []observability.Alert
	Decisions    []store.DecisionRecord
	Now          time.Time
}

func (s *Server) buildStatusData() statusData {
	risk := s.mgr.Status()
	data := statusData{Risk: risk, Now: time.Now().UTC()}
	if s.reconcileStatus != nil {
		data.Reconcile = s.reconcileStatus()
		data.HasReconcile = !data.Reconcile.CheckedAt.IsZero() || data.Reconcile.Error != ""
	}
	if s.alerts != nil {
		data.Alerts = s.alerts(5)
	}
	if s.decisions != nil {
		if ds, err := s.decisions(5); err == nil {
			data.Decisions = ds
		}
	}
	return data
}

func (s *Server) handleUIStatus(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "status", s.buildStatusData())
}

type auditPageData struct {
	Records []store.AuditRecord
	Error   string
}

func (s *Server) handleAuditPage(w http.ResponseWriter, _ *http.Request) {
	var data auditPageData
	if s.audit == nil {
		data.Error = "audit source not configured"
	} else {
		recs, err := s.audit(200)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Records = recs
		}
	}
	s.render(w, "audit", data)
}

type tradeLogRow struct {
	Time          time.Time
	BotID         string
	Symbol        string
	Side          string
	OrderID       string
	Price         float64
	Qty           float64
	Notional      float64
	Fee           float64
	Position      float64
	AvgEntry      float64
	Realized      float64
	RealizedNet   float64
	CumulativePnL float64
	IsBuy         bool
}

type tradeStats struct {
	Count    int
	Buys     int
	Sells    int
	Winners  int
	Losers   int
	Fees     float64
	Realized float64
	Position float64
	AvgEntry float64
	WinRate  float64
}

// enrichTrades computes running position, average entry and realized PnL per
// fill. Input is newest-first (store order); output is also newest-first.
func enrichTrades(trades []store.TradeRecord) []tradeLogRow {
	ordered := make([]store.TradeRecord, len(trades))
	for i := range trades {
		ordered[i] = trades[len(trades)-1-i]
	}
	type posState struct {
		qty, avg, cum float64
	}
	states := map[string]*posState{}
	out := make([]tradeLogRow, 0, len(ordered))
	for _, tr := range ordered {
		st := states[tr.BotID]
		if st == nil {
			st = &posState{}
			states[tr.BotID] = st
		}
		isBuy := strings.EqualFold(tr.Side, "BUY")
		row := tradeLogRow{
			Time: tr.TS, BotID: tr.BotID, Symbol: tr.Symbol, Side: strings.ToUpper(tr.Side),
			OrderID: tr.OrderID, Price: tr.Price, Qty: tr.Qty, Notional: tr.Price * tr.Qty,
			Fee: tr.Fee, IsBuy: isBuy,
		}
		if isBuy {
			newQty := st.qty + tr.Qty
			if newQty > 0 {
				st.avg = (st.avg*st.qty + tr.Price*tr.Qty) / newQty
			}
			st.qty = newQty
		} else {
			closeQty := tr.Qty
			if closeQty > st.qty {
				closeQty = st.qty
			}
			realized := (tr.Price - st.avg) * closeQty
			st.cum += realized
			st.qty -= closeQty
			if st.qty <= 1e-12 {
				st.qty = 0
				st.avg = 0
			}
			row.Realized = realized
			row.RealizedNet = realized - tr.Fee
		}
		row.Position = st.qty
		row.AvgEntry = st.avg
		row.CumulativePnL = st.cum
		out = append(out, row)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func computeTradeStats(rows []tradeLogRow) tradeStats {
	var st tradeStats
	st.Count = len(rows)
	for _, r := range rows {
		st.Fees += r.Fee
		if r.IsBuy {
			st.Buys++
		} else {
			st.Sells++
			st.Realized += r.Realized
			if r.Realized > 0 {
				st.Winners++
			} else {
				st.Losers++
			}
		}
	}
	if len(rows) > 0 {
		st.Position = rows[0].Position
		st.AvgEntry = rows[0].AvgEntry
	}
	if st.Sells > 0 {
		st.WinRate = float64(st.Winners) / float64(st.Sells) * 100
	}
	return st
}

type tradesPageData struct {
	Rows  []tradeLogRow
	Stats tradeStats
	Bot   string
	Error string
}

func (s *Server) handleTradesPage(w http.ResponseWriter, r *http.Request) {
	bot := r.URL.Query().Get("bot")
	data := tradesPageData{Bot: bot}
	if s.trades == nil {
		data.Error = "trades source not configured"
	} else {
		trs, err := s.trades(bot, 500)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Rows = enrichTrades(trs)
			data.Stats = computeTradeStats(data.Rows)
		}
	}
	s.render(w, "trades", data)
}

type decisionsPageData struct {
	Decisions []store.DecisionRecord
	Error     string
}

func (s *Server) handleDecisionsPage(w http.ResponseWriter, _ *http.Request) {
	var data decisionsPageData
	if s.decisions == nil {
		data.Error = "decisions source not configured"
	} else {
		recs, err := s.decisions(200)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Decisions = recs
		}
	}
	s.render(w, "decisions", data)
}

type historyPageData struct {
	Points     []store.EquityTotal
	PointsJSON template.JS
	Error      string
}

func (s *Server) handleHistoryPage(w http.ResponseWriter, _ *http.Request) {
	data := historyPageData{PointsJSON: template.JS("[]")}
	if s.equityTotals == nil {
		data.Error = "equity history not configured"
	} else {
		pts, err := s.equityTotals(1000)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Points = pts
			if b, err := json.Marshal(pts); err == nil {
				data.PointsJSON = template.JS(b)
			}
		}
	}
	s.render(w, "history", data)
}

type forecastNewsRow struct {
	Symbol      string
	HasForecast bool
	F           forecast.Forecast
	ErrForecast string
	HasNews     bool
	News        news.Summary
	ErrNews     string
}

type forwardView struct {
	Name       string
	UpdatedAt  string
	ReceivedAt time.Time
	Stale      bool
	Pretty     string
}

type forecastPageData struct {
	Rows    []forecastNewsRow
	Forward []forwardView
	Error   string
}

func (s *Server) handleForecastPage(w http.ResponseWriter, r *http.Request) {
	var data forecastPageData
	for _, sym := range s.symbols {
		row := forecastNewsRow{Symbol: sym}
		if s.forecastFn == nil {
			row.ErrForecast = "forecast source not configured"
		} else if fc, err := s.forecastFn(r.Context(), sym, "1h"); err != nil {
			row.ErrForecast = err.Error()
		} else {
			row.HasForecast = true
			row.F = fc
		}
		if s.newsFn == nil {
			row.ErrNews = "news source not configured"
		} else if ns, err := s.newsFn(r.Context(), sym, 24); err != nil {
			row.ErrNews = err.Error()
		} else {
			row.HasNews = true
			row.News = ns
		}
		data.Rows = append(data.Rows, row)
	}
	if s.forward != nil {
		for _, run := range s.forward() {
			var pretty []byte
			if len(run.Summary) > 0 {
				var v any
				if json.Unmarshal(run.Summary, &v) == nil {
					pretty, _ = json.MarshalIndent(v, "", "  ")
				}
			}
			if len(pretty) == 0 {
				pretty = run.Summary
			}
			data.Forward = append(data.Forward, forwardView{
				Name: run.Name, UpdatedAt: run.UpdatedAt, ReceivedAt: run.ReceivedAt,
				Stale: run.Stale, Pretty: string(pretty),
			})
		}
	}
	s.render(w, "forecast", data)
}

type logsPageData struct {
	Lines []string
	Error string
}

func (s *Server) handleLogsPage(w http.ResponseWriter, _ *http.Request) {
	var data logsPageData
	if s.logs == nil {
		data.Error = "log source not configured"
	} else if lines, err := s.logs(300); err != nil {
		data.Error = err.Error()
	} else {
		data.Lines = lines
	}
	s.render(w, "logs", data)
}

type alertsPageData struct {
	Alerts []observability.Alert
	Error  string
}

func (s *Server) handleAlertsPage(w http.ResponseWriter, _ *http.Request) {
	var data alertsPageData
	if s.alerts == nil {
		data.Error = "alerts source not configured"
	} else {
		data.Alerts = s.alerts(100)
	}
	s.render(w, "alerts", data)
}

type timelineEntry struct {
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Agent      string    `json:"agent,omitempty"`
	Summary    string    `json:"summary"`
	Detail     string    `json:"detail,omitempty"`
	DecisionID int64     `json:"decisionId,omitempty"`
	Warning    bool      `json:"warning,omitempty"`
}

type agentPageData struct {
	Entries        []timelineEntry
	DecisionFilter int64
	Error          string
}

func (s *Server) handleAgentPage(w http.ResponseWriter, r *http.Request) {
	filter, _ := strconv.ParseInt(r.URL.Query().Get("decision"), 10, 64)
	data := agentPageData{DecisionFilter: filter}
	var entries []timelineEntry

	if s.decisions != nil {
		if ds, err := s.decisions(300); err != nil {
			data.Error = err.Error()
		} else {
			for _, d := range ds {
				if filter > 0 && d.ID != filter {
					continue
				}
				agent := d.Agent
				if d.Session != "" {
					if agent != "" {
						agent += "/"
					}
					agent += d.Session
				}
				entries = append(entries, timelineEntry{
					Time: d.TS, Kind: "decision", Agent: agent,
					Summary:    fmt.Sprintf("#%d %s", d.ID, d.Action),
					Detail:     strings.TrimSpace(d.Summary + " — " + d.Rationale),
					DecisionID: d.ID,
				})
			}
		}
	}
	if s.agentActions != nil {
		acts, err := s.agentActions(filter, 300)
		if err != nil {
			data.Error = err.Error()
		} else {
			for _, a := range acts {
				agent := a.Agent
				if a.Session != "" {
					if agent != "" {
						agent += "/"
					}
					agent += a.Session
				}
				detail := a.Args
				if a.Result != "" {
					detail += " → " + a.Result
				}
				if a.Error != "" {
					detail += " ERROR: " + a.Error
				}
				detail = fmt.Sprintf("%s (%dms)", detail, a.DurationMS)
				entries = append(entries, timelineEntry{
					Time: a.TS, Kind: "tool", Agent: agent,
					Summary: a.Tool, Detail: detail, DecisionID: a.DecisionID,
					Warning: a.Mutating && a.DecisionID == 0,
				})
			}
		}
	}
	if filter == 0 {
		if s.audit != nil {
			if recs, err := s.audit(100); err == nil {
				for _, a := range recs {
					entries = append(entries, timelineEntry{
						Time: a.TS, Kind: "audit", Agent: a.Actor, Summary: a.Action, Detail: a.Detail,
					})
				}
			}
		}
		if s.trades != nil {
			if trs, err := s.trades("", 100); err == nil {
				for _, tr := range trs {
					entries = append(entries, timelineEntry{
						Time: tr.TS, Kind: "trade", Agent: tr.BotID,
						Summary: fmt.Sprintf("%s %s @ %.4f x %.6f", tr.Side, tr.Symbol, tr.Price, tr.Qty),
						Detail:  fmt.Sprintf("fee=%.6f order=%s", tr.Fee, tr.OrderID),
					})
				}
			}
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Time.After(entries[j].Time) })
	if len(entries) > 300 {
		entries = entries[:300]
	}
	data.Entries = entries
	if r.URL.Query().Get("format") == "json" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"decision": filter, "generatedAt": time.Now().UTC(), "timeline": entries,
		})
		return
	}
	s.render(w, "agent", data)
}

// ArchivedBot holds bot metadata plus first/last persisted equity snapshots.
type ArchivedBot struct {
	Record store.BotRecord
	First  *store.EquityRecord
	Last   *store.EquityRecord
}

// BotArchiveFunc looks up a stopped/archived bot.
type BotArchiveFunc func(id string) (ArchivedBot, bool)

// SetBotArchive attaches an archived-bot lookup source.
func (s *Server) SetBotArchive(f BotArchiveFunc) { s.botArchive = f }

type openOrderRow struct {
	ID    string
	Side  string
	Price float64
	Qty   float64
}

func extractOpenOrders(state any) []openOrderRow {
	views := strategy.OpenOrders(state)
	out := make([]openOrderRow, 0, len(views))
	for _, o := range views {
		out = append(out, openOrderRow{ID: o.ID, Side: string(o.Side), Price: o.Price, Qty: o.Qty})
	}
	return out
}

type protectionView struct {
	Has                     bool
	Paused                  bool
	GuardPaused             bool
	PauseReason             string
	PausePrice              float64
	ShiftsUsed              int
	MaxShifts               int
	Drawdown                float64
	MaxLoss                 float64
	MaxLossPct              float64
	Center                  float64
	Price                   float64
	Pauses                  int
	Resumes                 int
	PriceChangeThresholdPct float64
	PauseDurationSec        float64
	NextStep                string
	Summary                 string
}

func numField(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

func buildProtectionView(state any, describe string) *protectionView {
	root, ok := state.(map[string]any)
	if !ok || root == nil {
		return nil
	}
	pv := &protectionView{Summary: describe}
	gridMap := root
	if _, hasGuard := root["guardPaused"]; hasGuard {
		pv.GuardPaused, _ = root["guardPaused"].(bool)
		pv.Pauses = int(numField(root["pauses"]))
		pv.Resumes = int(numField(root["resumes"]))
		if inner, ok := root["grid"].(map[string]any); ok {
			gridMap = inner
		}
	}
	_, hasGridProtection := gridMap["shiftsUsed"]
	if !hasGridProtection && !pv.GuardPaused {
		return nil
	}
	pv.Has = true
	pv.Paused, _ = root["paused"].(bool)
	pv.PauseReason, _ = gridMap["pauseReason"].(string)
	pv.PausePrice = numField(gridMap["pausePrice"])
	pv.ShiftsUsed = int(numField(gridMap["shiftsUsed"]))
	pv.MaxShifts = int(numField(gridMap["maxShifts"]))
	pv.Drawdown = numField(gridMap["drawdown"])
	pv.MaxLoss = numField(gridMap["maxLoss"])
	pv.MaxLossPct = numField(gridMap["maxLossPct"])
	pv.Center = numField(gridMap["center"])
	pv.Price = numField(gridMap["price"])
	pv.PriceChangeThresholdPct = numField(gridMap["priceChangeThreshold"]) * 100
	pv.PauseDurationSec = numField(gridMap["pauseDurationSec"])
	if pv.GuardPaused {
		pv.NextStep = "Waiting for the market to calm down (trend/volatility guard). Recenter now clears the pause manually."
	} else if pv.Paused {
		var waits []string
		if pv.PriceChangeThresholdPct > 0 && pv.PausePrice > 0 {
			waits = append(waits, fmt.Sprintf("price moves %.2f%% from $%.2f", pv.PriceChangeThresholdPct, pv.PausePrice))
		}
		if pv.PauseDurationSec > 0 {
			waits = append(waits, fmt.Sprintf("%s passes", (time.Duration(pv.PauseDurationSec)*time.Second).String()))
		}
		if len(waits) > 0 {
			pv.NextStep = "Resume when " + strings.Join(waits, " or ") + ", or click Recenter now."
		} else {
			pv.NextStep = "Click Recenter now to restart the grid."
		}
	} else if pv.MaxShifts > 0 {
		pv.NextStep = fmt.Sprintf("Shifts used: %d/%d. Grid shifts on protection loss or when price leaves the range too far.", pv.ShiftsUsed, pv.MaxShifts)
	} else {
		pv.NextStep = "Grid protection is active (unlimited shifts)."
	}
	return pv
}

type botDetailData struct {
	ID           string
	RunID        string
	Symbol       string
	Strategy     string
	ParamsJSON   string
	Running      bool
	Archived     bool
	BudgetQuote  float64
	BudgetBase   float64
	MarketPrice  float64
	NetWorth     float64
	InitialWorth float64
	PnL          float64
	ReturnPct    float64
	Realized     float64
	RealizedNet  float64
	Unrealized   float64
	Fees         float64
	Ticks        int64
	LastError    string
	CreatedAt    time.Time
	Trades       []tradeLogRow
	Stats        tradeStats
	OpenOrders   []openOrderRow
	Protection   *protectionView
	StateJSON    string
	Audit        []store.AuditRecord
}

func (s *Server) botAudit(id string) []store.AuditRecord {
	if s.audit == nil {
		return nil
	}
	recs, err := s.audit(300)
	if err != nil {
		return nil
	}
	var out []store.AuditRecord
	for _, a := range recs {
		if a.Detail == id || strings.Contains(a.Detail, id) {
			out = append(out, a)
		}
	}
	return out
}

func (s *Server) buildBotDetail(id string) (botDetailData, bool) {
	var data botDetailData
	var botID string
	if rec, ok := s.mgr.Get(id); ok {
		st := rec.Bot.Status()
		price := rec.Bot.MarketPrice()
		snap := rec.Ledger.Snapshot(price)
		init := rec.Ledger.InitialWorth()
		pnl := snap.NetWorth - init
		ret := 0.0
		if init > 0 {
			ret = pnl / init * 100
		}
		state := rec.Bot.State()
		stateJSON := ""
		if b, err := json.MarshalIndent(state, "", "  "); err == nil {
			stateJSON = string(b)
		}
		desc := rec.Bot.Describe()
		data = botDetailData{
			ID: rec.ID, RunID: rec.RunID, Symbol: rec.Symbol, Strategy: rec.Strategy, ParamsJSON: rec.ParamsJSON,
			Running: st.Running, BudgetQuote: rec.BudgetQuote, BudgetBase: rec.BudgetBase,
			MarketPrice: price, NetWorth: snap.NetWorth, InitialWorth: init, PnL: pnl, ReturnPct: ret,
			Realized: snap.Realized, RealizedNet: snap.RealizedNet, Unrealized: snap.Unrealized, Fees: snap.Fees,
			Ticks: st.Ticks, LastError: st.LastError, CreatedAt: rec.CreatedAt,
			OpenOrders: extractOpenOrders(state), Protection: buildProtectionView(state, desc),
			StateJSON: stateJSON,
		}
		botID = rec.ID
	} else if s.botArchive != nil {
		if arch, ok := s.botArchive(id); ok {
			rec := arch.Record
			data = botDetailData{
				ID: rec.ID, RunID: rec.RunID, Symbol: rec.Symbol, Strategy: rec.Strategy, ParamsJSON: rec.ParamsJSON,
				Archived: true, BudgetQuote: rec.BudgetQuote, BudgetBase: rec.BudgetBase,
				CreatedAt: rec.CreatedAt, StateJSON: "{}",
			}
			if arch.Last != nil {
				data.NetWorth = arch.Last.NetWorth
				data.Realized = arch.Last.Realized
				data.Unrealized = arch.Last.Unrealized
				data.LastError = "bot stopped (archived)"
			}
			if arch.First != nil {
				data.InitialWorth = arch.First.NetWorth
			}
			if data.InitialWorth != 0 {
				data.PnL = data.NetWorth - data.InitialWorth
				data.ReturnPct = data.PnL / data.InitialWorth * 100
			}
			botID = rec.ID
		} else {
			return data, false
		}
	} else {
		return data, false
	}
	if s.trades != nil {
		if trs, err := s.trades(botID, 500); err == nil {
			data.Trades = enrichTrades(trs)
			data.Stats = computeTradeStats(data.Trades)
			if data.Fees == 0 {
				data.Fees = data.Stats.Fees
			}
		}
	}
	data.Audit = s.botAudit(botID)
	return data, true
}

func (s *Server) handleBotDetail(w http.ResponseWriter, r *http.Request) {
	data, ok := s.buildBotDetail(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.render(w, "botdetail", data)
}

func (s *Server) handleBotDetailLive(w http.ResponseWriter, r *http.Request) {
	data, ok := s.buildBotDetail(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.render(w, "botlive", data)
}
