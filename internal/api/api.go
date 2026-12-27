package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/analytics"
	"greeschenko/projectGullveig/internal/automation"
	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/portfolio"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/templates"
	"greeschenko/projectGullveig/internal/watch"
)

var errNoKlines = errors.New("klines source not configured")

// PriceFunc resolves a symbol's current price (used when a start request omits
// startPrice). May be nil for tests that always provide startPrice.
type PriceFunc func(ctx context.Context, symbol string) (float64, error)

// KlinesFunc fetches historical candles.
type KlinesFunc func(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error)

// EquityFunc returns a bot's equity history.
type EquityFunc func(botID string, limit int) (any, error)

// Reconcile compares expected (virtual) balances with the real account.
type Reconcile struct {
	QuoteExpected float64                        `json:"quoteExpected"`
	QuoteActual   float64                        `json:"quoteActual"`
	BaseExpected  float64                        `json:"baseExpected"`
	BaseActual    float64                        `json:"baseActual"`
	Assets        []observability.AssetReconcile `json:"assets,omitempty"`
}

// ReconcileFunc computes a reconciliation snapshot.
type ReconcileFunc func(ctx context.Context) (Reconcile, error)

// NewsFunc returns an aggregated news sentiment summary.
type NewsFunc func(ctx context.Context, symbol string, windowHours int) (news.Summary, error)

// AuditFunc, TradesFunc, EquityTotalsFunc and DecisionsFunc expose persisted
// operational history.
type (
	AuditFunc        func(limit int) (any, error)
	TradesFunc       func(botID string, limit int) (any, error)
	EquityTotalsFunc func(limit int) (any, error)
	DecisionsFunc    func(limit int) (any, error)
	DecisionSaver    func(summary, rationale, action, agent, session string) (int64, error)
	AgentActionsFunc func(decisionID int64, limit int) (any, error)
	AgentActionSaver func(AgentActionInput) (int64, error)
	StrategiesFunc   func() any
	// TradesQueryFunc supports filtered/paginated trade history.
	TradesQueryFunc       func(ctx context.Context, q TradeQuery) (any, error)
	EquityTotalsQueryFunc func(ctx context.Context, from, to string, limit, points int) (any, error)
	BotEquityQueryFunc    func(ctx context.Context, botID string, from, to string, limit int) (any, error)
)

// TradeQuery is a filter for trade history endpoints.
type TradeQuery struct {
	RunID  string `json:"runId,omitempty"`
	BotID  string `json:"botId,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	Side   string `json:"side,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

// AgentActionInput is a traced MCP/agent tool invocation sent by mcpserver.
type AgentActionInput struct {
	Agent      string `json:"agent"`
	Session    string `json:"session"`
	DecisionID int64  `json:"decisionId"`
	Tool       string `json:"tool"`
	Args       string `json:"args"`
	Result     string `json:"result"`
	Error      string `json:"error"`
	DurationMS int64  `json:"durationMs"`
	Mutating   bool   `json:"mutating"`
}

// Server exposes the control plane over HTTP.
type Server struct {
	mgr     *manager.Manager
	price   PriceFunc
	bus     *events.Bus
	klines  KlinesFunc
	symbols []string
	equity  EquityFunc

	settingsSaver     func(manager.RiskLimits) error
	reconcile         ReconcileFunc
	news              NewsFunc
	tracker           *observability.Tracker
	forward           *observability.ForwardRegistry
	audit             AuditFunc
	trades            TradesFunc
	equityTotals      EquityTotalsFunc
	decisions         DecisionsFunc
	decisionSaver     DecisionSaver
	agentActions      AgentActionsFunc
	actionSaver       AgentActionSaver
	chatSvc           *chat.Service
	strategies        StrategiesFunc
	balances          BalancesFunc
	tradesQuery       TradesQueryFunc
	equityTotalsQuery EquityTotalsQueryFunc
	botEquityQuery    BotEquityQueryFunc
	automation        *automation.Engine
	rulesSaver        func([]automation.Rule) error
	analyticsFn       func(ctx context.Context, period string, from, to time.Time) (analytics.Report, error)
	templatesList     []templates.Template
	templatesSaver    func([]templates.Template) error
	watchEngine       *watch.Engine
	reviewSched       *watch.Scheduler
	watchLog          *watch.Log
	portfolio         *portfolio.Service
}

// AccountBalance is a full account asset balance view for /balances.
type AccountBalance struct {
	Asset      string  `json:"asset"`
	Free       float64 `json:"free"`
	Locked     float64 `json:"locked"`
	Total      float64 `json:"total"`
	Role       string  `json:"role,omitempty"`
	Configured bool    `json:"configured,omitempty"`
	Tracked    bool    `json:"tracked,omitempty"`
	Reserved   float64 `json:"reserved,omitempty"`
	Available  float64 `json:"available,omitempty"`
	Note       string  `json:"note,omitempty"`
}

// BalancesFunc computes all non-zero account balances with bot reservations.
type BalancesFunc func(ctx context.Context) ([]AccountBalance, error)

// SetBalances attaches an account-balances source.
func (s *Server) SetBalances(f BalancesFunc) { s.balances = f }

func New(mgr *manager.Manager, price PriceFunc) *Server {
	return &Server{mgr: mgr, price: price}
}

// SetBus attaches an event bus for live updates.
func (s *Server) SetBus(bus *events.Bus) { s.bus = bus }

// SetKlines attaches a candle source for analytics/backtests.
func (s *Server) SetKlines(f KlinesFunc) { s.klines = f }

// SetSymbols sets the tradable symbol whitelist everywhere (API + manager).
func (s *Server) SetSymbols(syms []string) {
	s.symbols = syms
	if s.mgr != nil {
		s.mgr.SetSymbols(syms)
	}
}

// SetEquity attaches an equity-history source.
func (s *Server) SetEquity(f EquityFunc) { s.equity = f }

// SetSettingsSaver attaches a hook to persist risk-limit changes.
func (s *Server) SetSettingsSaver(f func(manager.RiskLimits) error) { s.settingsSaver = f }

// SetReconcile attaches a reconciliation source.
func (s *Server) SetReconcile(f ReconcileFunc) { s.reconcile = f }

// SetNews attaches a news sentiment source.
func (s *Server) SetNews(f NewsFunc) { s.news = f }

// SetTracker attaches the live observability tracker.
func (s *Server) SetTracker(t *observability.Tracker) { s.tracker = t }

// SetForwardRegistry attaches the forward-run summary registry.
func (s *Server) SetForwardRegistry(r *observability.ForwardRegistry) { s.forward = r }

// SetAudit attaches an audit-log source.
func (s *Server) SetAudit(f AuditFunc) { s.audit = f }

// SetTrades attaches a trades source.
func (s *Server) SetTrades(f TradesFunc) { s.trades = f }

// SetTradesQuery attaches a filtered/paginated trades source.
func (s *Server) SetTradesQuery(f TradesQueryFunc) { s.tradesQuery = f }

// SetEquityTotalsQuery attaches a range/downsampling equity-totals source.
func (s *Server) SetEquityTotalsQuery(f EquityTotalsQueryFunc) { s.equityTotalsQuery = f }

// SetBotEquityQuery attaches a filtered bot-equity source.
func (s *Server) SetBotEquityQuery(f BotEquityQueryFunc) { s.botEquityQuery = f }

// SetAutomation attaches the automation rule engine.
func (s *Server) SetAutomation(eng *automation.Engine) { s.automation = eng }

// SetAutomationRulesSaver persists automation rules.
func (s *Server) SetAutomationRulesSaver(f func([]automation.Rule) error) { s.rulesSaver = f }

// SetWatchEngine attaches the persisted watch-plan engine.
func (s *Server) SetWatchEngine(eng *watch.Engine) { s.watchEngine = eng }

// SetReviewScheduler attaches the periodic agent review scheduler.
func (s *Server) SetReviewScheduler(sched *watch.Scheduler) { s.reviewSched = sched }

// SetWatchLog attaches the structured watcher/scheduler log source.
func (s *Server) SetWatchLog(l *watch.Log) { s.watchLog = l }

// SetAnalytics attaches the portfolio analytics source.
func (s *Server) SetAnalytics(f func(ctx context.Context, period string, from, to time.Time) (analytics.Report, error)) {
	s.analyticsFn = f
}

// SetTemplates loads strategy templates and optional persistence hook.
func (s *Server) SetTemplates(list []templates.Template, saver func([]templates.Template) error) {
	s.templatesList = append([]templates.Template(nil), list...)
	s.templatesSaver = saver
}

// SetEquityTotals attaches an aggregated equity-history source.
func (s *Server) SetEquityTotals(f EquityTotalsFunc) { s.equityTotals = f }

// SetDecisions attaches an agent-decisions source.
func (s *Server) SetDecisions(f DecisionsFunc) { s.decisions = f }

// SetDecisionSaver attaches a persistence hook for agent decisions.
func (s *Server) SetDecisionSaver(f DecisionSaver) { s.decisionSaver = f }

// SetAgentActions attaches an agent tool-invocation history source.
func (s *Server) SetAgentActions(f AgentActionsFunc) { s.agentActions = f }

// SetAgentActionSaver attaches a persistence hook for agent tool invocations.
func (s *Server) SetAgentActionSaver(f AgentActionSaver) { s.actionSaver = f }

// SetStrategies attaches a strategy-catalog source.
func (s *Server) SetStrategies(f StrategiesFunc) { s.strategies = f }

func (s *Server) publish(eventType string, data map[string]any) {
	if s.bus != nil {
		s.bus.Publish(events.Event{Type: eventType, Data: data})
	}
}

// Handler returns a standalone HTTP handler with all routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return mux
}

// Mount registers the API under a path prefix (e.g. "/api") on root, keeping
// root routes available for backward compatibility.
func (s *Server) Mount(root *http.ServeMux, prefix string) {
	sub := http.NewServeMux()
	s.Register(sub)
	root.Handle(prefix+"/", http.StripPrefix(prefix, sub))
}

// Register adds API routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /budget", s.handleBudget)
	mux.HandleFunc("GET /balances", s.handleBalances)
	mux.HandleFunc("POST /base/allocate", s.handleAllocateBase)
	mux.HandleFunc("GET /bots", s.handleListBots)
	mux.HandleFunc("POST /bots", s.handleStartBot)
	mux.HandleFunc("GET /bots/{id}", s.handleGetBot)
	mux.HandleFunc("GET /bots/{id}/ticks", s.handleBotTicks)
	mux.HandleFunc("DELETE /bots/{id}", s.handleStopBot)
	mux.HandleFunc("POST /bots/{id}/recenter", s.handleRecenterBot)
	mux.HandleFunc("POST /bots/{id}/flatten", s.handleFlattenBot)
	mux.HandleFunc("POST /emergency-flatten", s.handleEmergencyFlatten)
	mux.HandleFunc("POST /close-positions", s.handleClosePositions)
	mux.HandleFunc("POST /emergency-stop", s.handleEmergencyStop)
	mux.HandleFunc("POST /resume", s.handleResume)
	mux.HandleFunc("POST /agent/decision", s.handleAgentDecision)
	mux.HandleFunc("POST /agent/actions", s.handlePostAgentAction)
	mux.HandleFunc("GET /agent/actions", s.handleGetAgentActions)
	mux.HandleFunc("GET /symbols", s.handleSymbols)
	mux.HandleFunc("GET /strategies", s.handleStrategies)
	mux.HandleFunc("GET /market/stats", s.handleMarketStats)
	mux.HandleFunc("GET /market/forecast", s.handleMarketForecast)
	mux.HandleFunc("GET /klines", s.handleKlines)
	mux.HandleFunc("GET /news/sentiment", s.handleNewsSentiment)
	mux.HandleFunc("POST /backtest", s.handleBacktest)
	mux.HandleFunc("POST /backtest/portfolio", s.handleBacktestPortfolio)
	mux.HandleFunc("PATCH /bots/{id}", s.handleUpdateBot)
	mux.HandleFunc("GET /portfolio", s.handlePortfolio)
	mux.HandleFunc("GET /portfolio/stats", s.handlePortfolioStats)
	mux.HandleFunc("GET /portfolio/equity", s.handlePortfolioEquity)
	mux.HandleFunc("GET /portfolio/baseline", s.handlePortfolioBaselineGet)
	mux.HandleFunc("PUT /portfolio/baseline", s.handlePortfolioBaselinePut)
	mux.HandleFunc("GET /pnl", s.handlePnL)
	mux.HandleFunc("GET /settings/risk", s.handleGetRisk)
	mux.HandleFunc("PUT /settings/risk", s.handlePutRisk)
	mux.HandleFunc("GET /bots/{id}/equity", s.handleBotEquity)
	mux.HandleFunc("GET /reconcile", s.handleReconcile)
	mux.HandleFunc("GET /status", s.handleStatus)
	mux.HandleFunc("GET /templates", s.handleListTemplates)
	mux.HandleFunc("PUT /templates", s.handlePutTemplates)
	mux.HandleFunc("POST /templates/{name}/apply", s.handleApplyTemplate)
	mux.HandleFunc("DELETE /templates/{name}", s.handleDeleteTemplate)
	mux.HandleFunc("GET /analytics/portfolio", s.handlePortfolioAnalytics)
	mux.HandleFunc("GET /automation/rules", s.handleGetAutomationRules)
	mux.HandleFunc("PUT /automation/rules", s.handlePutAutomationRules)
	mux.HandleFunc("POST /automation/evaluate", s.handleEvaluateAutomation)
	mux.HandleFunc("GET /automation/results", s.handleAutomationResults)
	mux.HandleFunc("GET /watch-plans", s.handleListWatchPlans)
	mux.HandleFunc("POST /watch-plans", s.handleCreateWatchPlan)
	mux.HandleFunc("GET /watch-plans/{id}", s.handleGetWatchPlan)
	mux.HandleFunc("PATCH /watch-plans/{id}", s.handleUpdateWatchPlan)
	mux.HandleFunc("DELETE /watch-plans/{id}", s.handleCancelWatchPlan)
	mux.HandleFunc("POST /watch-plans/{id}/start", s.handleStartWatchPlan)
	mux.HandleFunc("GET /agent/review", s.handleAgentReviewStatus)
	mux.HandleFunc("PUT /agent/review/settings", s.handlePutAgentReviewSettings)
	mux.HandleFunc("POST /agent/review/run", s.handleRunAgentReview)
	mux.HandleFunc("POST /agent/review/stop", s.handleStopAgentReview)
	mux.HandleFunc("GET /watch/log", s.handleWatchLog)
	mux.HandleFunc("GET /alerts", s.handleAlerts)
	mux.HandleFunc("POST /alerts/{id}/ack", s.handleAckAlert)
	mux.HandleFunc("POST /alerts/{id}/ignore", s.handleIgnoreAlert)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("GET /audit", s.handleAudit)
	mux.HandleFunc("GET /trades", s.handleTrades)
	mux.HandleFunc("GET /equity/totals", s.handleEquityTotals)
	mux.HandleFunc("GET /decisions", s.handleDecisions)
	mux.HandleFunc("GET /export/trades.csv", s.handleExportTrades)
	mux.HandleFunc("GET /export/audit.csv", s.handleExportAudit)
	mux.HandleFunc("GET /export/decisions.csv", s.handleExportDecisions)
	mux.HandleFunc("GET /export/equity.csv", s.handleExportEquity)
	mux.HandleFunc("GET /forward", s.handleForwardList)
	mux.HandleFunc("POST /forward/{name}", s.handleForwardPut)
	mux.HandleFunc("GET /forward/{name}", s.handleForwardGet)
	mux.HandleFunc("GET /chart-data", s.handleChartData)
	mux.HandleFunc("GET /chat/status", s.handleChatStatus)
	mux.HandleFunc("GET /chat/bootstrap", s.handleChatBootstrap)
	mux.HandleFunc("POST /chat/messages", s.handleChatMessages)
	mux.HandleFunc("POST /chat/stop", s.handleChatStop)
	mux.HandleFunc("POST /chat/reset", s.handleChatReset)
	mux.HandleFunc("POST /chat/model", s.handleChatModel)
	mux.HandleFunc("POST /chat/permissions/{requestID}", s.handleChatPermission)
	mux.HandleFunc("GET /chat/events", s.handleChatEvents)
	mux.HandleFunc("GET /chat/runs", s.handleChatRuns)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleBalances(w http.ResponseWriter, r *http.Request) {
	if s.balances == nil {
		writeError(w, http.StatusNotImplemented, "balances source not configured")
		return
	}
	rows, err := s.balances(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if rows == nil {
		rows = []AccountBalance{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"balances": rows})
}

func (s *Server) handleBudget(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"reservedQuote":  s.mgr.ReservedQuote(),
		"reservedBase":   s.mgr.ReservedBase(),
		"availableQuote": s.mgr.AvailableQuote(),
		"availableBase":  s.mgr.AvailableBase(),
		"reservedBases":  s.mgr.ReservedBases(),
		"baseBalances":   s.mgr.BaseBalances(),
		"halted":         s.mgr.Halted(),
	})
}

func (s *Server) handleListBots(w http.ResponseWriter, _ *http.Request) {
	recs := s.mgr.List()
	views := make([]botView, 0, len(recs))
	for _, r := range recs {
		views = append(views, toView(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": views})
}

func (s *Server) handleGetBot(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "bot not found")
		return
	}
	writeJSON(w, http.StatusOK, toView(rec))
}

func (s *Server) handleBacktestPortfolio(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Allocations []backtest.PortfolioAllocation `json:"allocations"`
		Interval    string                         `json:"interval"`
		Limit       int                            `json:"limit"`
		Fee         float64                        `json:"fee"`
		Regime      string                         `json:"regime"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.Allocations) == 0 {
		writeError(w, http.StatusBadRequest, "allocations are required")
		return
	}
	interval := req.Interval
	if interval == "" {
		interval = "1h"
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	candles := map[string][]exchange.Kline{}
	for _, a := range req.Allocations {
		if _, ok := candles[a.Symbol]; ok {
			continue
		}
		if req.Regime != "" {
			candles[a.Symbol] = backtest.SyntheticKlines(req.Regime, limit, 100, intervalFromString(interval))
			continue
		}
		ks, err := s.fetchKlines(r.Context(), a.Symbol, interval, limit)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		candles[a.Symbol] = ks
	}
	res, err := backtest.RunPortfolio(backtest.PortfolioBacktestConfig{
		Allocations: req.Allocations, FeeRate: req.Fee, Candles: candles,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleBotTicks(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.mgr.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "bot not found")
		return
	}
	limit := queryInt(r, "limit", 50)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": rec.ID, "runId": rec.RunID, "ticks": rec.Bot.TickLog(limit),
	})
}

type startRequest struct {
	Symbol          string         `json:"symbol"`
	Strategy        string         `json:"strategy"`
	Params          map[string]any `json:"params"`
	BudgetQuote     float64        `json:"budgetQuote"`
	BudgetBase      float64        `json:"budgetBase"`
	IntervalSeconds float64        `json:"intervalSeconds"`
	StartPrice      float64        `json:"startPrice"`
	AutoBuyBase     bool           `json:"autoBuyBase,omitempty"`
}

func (s *Server) handleStartBot(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Symbol == "" || req.Strategy == "" {
		writeError(w, http.StatusBadRequest, "symbol and strategy are required")
		return
	}

	price := req.StartPrice
	if price <= 0 {
		if s.price == nil {
			writeError(w, http.StatusBadRequest, "startPrice required")
			return
		}
		p, err := s.price(r.Context(), req.Symbol)
		if err != nil {
			writeError(w, http.StatusBadGateway, "price lookup failed: "+err.Error())
			return
		}
		price = p
	}

	interval := time.Duration(req.IntervalSeconds * float64(time.Second))
	if interval <= 0 {
		interval = 15 * time.Second
	}

	if req.AutoBuyBase && req.BudgetBase > 0 {
		baseAsset, _ := parseBaseAsset(req.Symbol)
		avail := s.mgr.AvailableBaseAsset(baseAsset)
		if avail < req.BudgetBase {
			missing := req.BudgetBase - avail
			quoteNeed := missing * price * 1.003 // include fee cushion
			if _, err := s.mgr.AllocateBase(r.Context(), req.Symbol, quoteNeed); err != nil {
				writeError(w, http.StatusBadRequest, "autoBuyBase failed: "+err.Error())
				return
			}
		}
	}
	id, err := s.mgr.Start(r.Context(), manager.StartRequest{
		Symbol:      req.Symbol,
		Strategy:    req.Strategy,
		Params:      req.Params,
		BudgetQuote: req.BudgetQuote,
		BudgetBase:  req.BudgetBase,
		Interval:    interval,
		StartPrice:  price,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("bot.started", withDecisionID(map[string]any{"id": id, "symbol": req.Symbol, "strategy": req.Strategy}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) handleStopBot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := s.mgr.Stop(ctx, id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.publish("bot.stopped", withDecisionID(map[string]any{"id": id}, decisionIDFromRequest(r)))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRecenterBot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := s.mgr.Recenter(ctx, id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("bot.recentered", withDecisionID(map[string]any{"id": id}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"status": "recentered"})
}

func (s *Server) handleFlattenBot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := s.mgr.FlattenBot(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "result": res})
		return
	}
	s.publish("bot.flattened", withDecisionID(map[string]any{"id": id, "result": res}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleClosePositions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	results, err := s.mgr.FlattenAll(ctx)
	s.publish("positions.closed", withDecisionID(map[string]any{"results": results}, decisionIDFromRequest(r)))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "results": results})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "closed", "results": results})
}

func (s *Server) handleEmergencyFlatten(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	results, err := s.mgr.EmergencyFlatten(ctx)
	s.publish("risk.emergency_flatten", withDecisionID(map[string]any{"results": results}, decisionIDFromRequest(r)))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "results": results, "halted": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "flattened", "halted": true, "results": results})
}

func (s *Server) handleEmergencyStop(w http.ResponseWriter, r *http.Request) {
	// Shutdown cancels exchange orders and may take a while; do not tie it to
	// the HTTP request context, which is cancelled when the client times out.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := s.mgr.EmergencyStop(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.publish("risk.emergency_stop", withDecisionID(map[string]any{}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"status": "stopped"})
}

// handleResume disengages the kill switch so new bots may start.
func parseBaseAsset(symbol string) (string, string) {
	// keep API independent of utils parsing details via small wrapper
	for _, q := range []string{"USDT", "USDC", "BUSD", "FDUSD", "BTC", "ETH", "BNB"} {
		if len(symbol) > len(q) && symbol[len(symbol)-len(q):] == q {
			return symbol[:len(symbol)-len(q)], q
		}
	}
	return symbol, ""
}

func (s *Server) handleAllocateBase(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Symbol      string  `json:"symbol"`
		QuoteAmount float64 `json:"quoteAmount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	res, err := s.mgr.AllocateBase(r.Context(), in.Symbol, in.QuoteAmount)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("base.allocated", withDecisionID(map[string]any{"symbol": res.Symbol, "qty": res.Qty, "quoteSpent": res.QuoteSpent}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
		Actor  string `json:"actor"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Actor == "" {
		in.Actor = r.Header.Get("X-Actor")
	}
	if in.Actor == "" {
		in.Actor = "api"
	}
	prev := s.mgr.HaltStatus()
	s.mgr.ResumeWithReason(in.Actor, in.Reason)
	s.publish("risk.resume", withDecisionID(map[string]any{
		"previousReason": prev.Reason, "reason": in.Reason, "actor": in.Actor,
	}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"status": "resumed", "previousHalt": prev})
}

type decisionRequest struct {
	Summary   string `json:"summary"`
	Rationale string `json:"rationale"`
	Action    string `json:"action"`
	Agent     string `json:"agent,omitempty"`
	Session   string `json:"session,omitempty"`
}

// handleAgentDecision records an agent's reasoning and publishes it for the UI.
func (s *Server) handleAgentDecision(w http.ResponseWriter, r *http.Request) {
	var d decisionRequest
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if d.Summary == "" {
		writeError(w, http.StatusBadRequest, "summary is required")
		return
	}
	var id int64
	if s.decisionSaver != nil {
		var err error
		id, err = s.decisionSaver(d.Summary, d.Rationale, d.Action, d.Agent, d.Session)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "persist decision: "+err.Error())
			return
		}
	}
	s.publish("agent.action", map[string]any{
		"id": id, "summary": d.Summary, "rationale": d.Rationale, "action": d.Action,
		"agent": d.Agent, "session": d.Session,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "recorded", "id": id})
}

func (s *Server) handlePostAgentAction(w http.ResponseWriter, r *http.Request) {
	var in AgentActionInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.Tool == "" {
		writeError(w, http.StatusBadRequest, "tool is required")
		return
	}
	if s.actionSaver == nil {
		writeError(w, http.StatusNotImplemented, "agent action sink not configured")
		return
	}
	id, err := s.actionSaver(in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "persist agent action: "+err.Error())
		return
	}
	if in.Mutating && in.DecisionID == 0 && s.tracker != nil {
		s.tracker.Raise(observability.Alert{
			Severity: observability.SeverityWarning, Type: "agent_action_without_decision",
			Message: fmt.Sprintf("%s called %s without a linked decision", in.Agent, in.Tool),
		})
	}
	s.publish("agent.tool", map[string]any{
		"id": id, "agent": in.Agent, "session": in.Session, "decisionId": in.DecisionID,
		"tool": in.Tool, "durationMs": in.DurationMS, "error": in.Error, "mutating": in.Mutating,
	})
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) handleGetAgentActions(w http.ResponseWriter, r *http.Request) {
	if s.agentActions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"actions": []any{}})
		return
	}
	decisionID, _ := strconv.ParseInt(r.URL.Query().Get("decision_id"), 10, 64)
	data, err := s.agentActions(decisionID, clampLimit(r, 100, 1000))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": data})
}

func decisionIDFromRequest(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.Header.Get("X-Decision-ID"), 10, 64)
	return id
}

func withDecisionID(data map[string]any, id int64) map[string]any {
	if id > 0 {
		data["decisionId"] = id
	}
	return data
}

func (s *Server) handleSymbols(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"symbols": s.symbols})
}

func (s *Server) handleStrategies(w http.ResponseWriter, _ *http.Request) {
	if s.strategies == nil {
		writeJSON(w, http.StatusOK, map[string]any{"strategies": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"strategies": s.strategies()})
}

func (s *Server) handlePortfolio(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Portfolio())
}

func (s *Server) handlePnL(w http.ResponseWriter, _ *http.Request) {
	p := s.mgr.Portfolio()
	writeJSON(w, http.StatusOK, map[string]any{
		"realized":      p.Realized,
		"realizedGross": p.RealizedGross,
		"realizedNet":   p.RealizedNet,
		"unrealized":    p.Unrealized,
		"fees":          p.Fees,
		"totalNetWorth": p.TotalNetWorth,
		"initialWorth":  p.InitialWorth,
		"totalPnL":      p.TotalPnL,
		"returnPct":     p.ReturnPct,
	})
}

func (s *Server) handleGetRisk(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Limits())
}

func (s *Server) handleBotEquity(w http.ResponseWriter, r *http.Request) {
	if s.botEquityQuery != nil {
		data, err := s.botEquityQuery(r.Context(), r.PathValue("id"), r.URL.Query().Get("from"), r.URL.Query().Get("to"), queryInt(r, "limit", 1000))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"equity": data})
		return
	}
	if s.equity == nil {
		writeError(w, http.StatusNotImplemented, "equity source not configured")
		return
	}
	data, err := s.equity(r.PathValue("id"), queryInt(r, "limit", 200))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"equity": data})
}

func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if s.reconcile == nil {
		writeError(w, http.StatusNotImplemented, "reconcile source not configured")
		return
	}
	data, err := s.reconcile(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if s.tracker != nil {
		s.tracker.RecordReconcile(observability.ReconcileStatus{
			CheckedAt: time.Now().UTC(), QuoteExpected: data.QuoteExpected, QuoteActual: data.QuoteActual,
			BaseExpected: data.BaseExpected, BaseActual: data.BaseActual, Assets: data.Assets,
		})
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handlePutRisk(w http.ResponseWriter, r *http.Request) {
	var l manager.RiskLimits
	if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	actor := r.Header.Get("X-Actor")
	if actor == "" {
		actor = "api"
	}
	s.mgr.UpdateLimits(actor, l)
	if s.settingsSaver != nil {
		_ = s.settingsSaver(l)
	}
	s.publish("settings.risk", withDecisionID(map[string]any{}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, l)
}

type updateBotRequest struct {
	Params          map[string]any `json:"params"`
	StartPrice      float64        `json:"startPrice"`
	IntervalSeconds float64        `json:"intervalSeconds"`
	Hot             *bool          `json:"hot,omitempty"`
}

func (s *Server) handleUpdateBot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, ok := s.mgr.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "bot not found")
		return
	}
	var req updateBotRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	price := req.StartPrice
	if price <= 0 {
		if s.price == nil {
			writeError(w, http.StatusBadRequest, "startPrice required")
			return
		}
		p, err := s.price(r.Context(), rec.Symbol)
		if err != nil {
			writeError(w, http.StatusBadGateway, "price lookup failed: "+err.Error())
			return
		}
		price = p
	}
	interval := time.Duration(req.IntervalSeconds * float64(time.Second))
	if interval <= 0 {
		interval = 15 * time.Second
	}
	hot := true
	if req.Hot != nil {
		hot = *req.Hot
	}
	var updateErr error
	if hot {
		updateErr = s.mgr.UpdateHot(r.Context(), id, req.Params, price, interval, true)
	} else {
		updateErr = s.mgr.Update(r.Context(), id, req.Params, price, interval)
	}
	if updateErr != nil {
		writeError(w, http.StatusBadRequest, updateErr.Error())
		return
	}
	s.publish("bot.updated", withDecisionID(map[string]any{"id": id, "hot": hot}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "hot": hot})
}

func (s *Server) handleMarketStats(w http.ResponseWriter, r *http.Request) {
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	ks, err := s.fetchKlines(r.Context(), symbol, queryDefault(r, "interval", "1h"), queryInt(r, "limit", 200))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, market.Summarize(symbol, ks))
}

func (s *Server) handleMarketForecast(w http.ResponseWriter, r *http.Request) {
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	interval := queryDefault(r, "interval", "1h")
	limit := queryInt(r, "limit", 200)
	ks, err := s.fetchKlines(r.Context(), symbol, interval, limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	fc := forecast.Analyze(symbol, interval, ks, forecast.Params{
		FeeRate:  queryFloat(r, "feeRate", 0.001),
		GridSize: queryInt(r, "gridSize", 20),
	})
	writeJSON(w, http.StatusOK, fc)
}

func (s *Server) handleNewsSentiment(w http.ResponseWriter, r *http.Request) {
	if s.news == nil {
		writeError(w, http.StatusNotImplemented, "news source not configured")
		return
	}
	symbol := r.URL.Query().Get("symbol")
	hours := queryInt(r, "windowHours", 24)
	if hours < 1 {
		hours = 1
	}
	if hours > 168 {
		hours = 168
	}
	sum, err := s.news(r.Context(), symbol, hours)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleKlines(w http.ResponseWriter, r *http.Request) {
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	ks, err := s.fetchKlines(r.Context(), symbol, queryDefault(r, "interval", "1h"), queryInt(r, "limit", 200))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"klines": ks})
}

type backtestRequest struct {
	Symbol                   string         `json:"symbol"`
	Strategy                 string         `json:"strategy"`
	Params                   map[string]any `json:"params"`
	Interval                 string         `json:"interval"`
	Limit                    int            `json:"limit"`
	Regime                   string         `json:"regime"`
	BudgetQuote              float64        `json:"budgetQuote"`
	BudgetBase               float64        `json:"budgetBase"`
	PriceRange               float64        `json:"priceRange"`
	GridSize                 int            `json:"gridSize"`
	TradeAmount              float64        `json:"tradeAmount"`
	Fee                      float64        `json:"fee"`
	MaxLoss                  float64        `json:"maxLoss"`
	MaxLossPct               float64        `json:"maxLossPct"`
	MaxShifts                int            `json:"maxShifts"`
	PauseDuration            float64        `json:"pauseDuration"`
	PriceChangeThreshold     float64        `json:"priceChangeThreshold"`
	ShiftThresholdMultiplier float64        `json:"shiftThresholdMultiplier"`
	MinShiftInterval         float64        `json:"minShiftInterval"`
}

func (s *Server) handleBacktest(w http.ResponseWriter, r *http.Request) {
	var req backtestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	interval := req.Interval
	if interval == "" {
		interval = "1h"
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	strategyName := req.Strategy
	if strategyName == "" {
		strategyName = "grid"
	}
	params := map[string]any{}
	for k, v := range req.Params {
		params[k] = v
	}
	setNum := func(k string, v float64) {
		if v != 0 {
			params[k] = v
		}
	}
	setNum("priceRange", req.PriceRange)
	setNum("gridSize", float64(req.GridSize))
	setNum("tradeAmount", req.TradeAmount)
	if _, ok := params["maxLoss"]; !ok && req.MaxLoss != 0 {
		params["maxLoss"] = req.MaxLoss
	}
	if _, ok := params["maxLossPct"]; !ok && req.MaxLossPct != 0 {
		params["maxLossPct"] = req.MaxLossPct
	}
	if _, ok := params["maxShifts"]; !ok && req.MaxShifts != 0 {
		params["maxShifts"] = float64(req.MaxShifts)
	}
	setNum("pauseDuration", req.PauseDuration)
	setNum("priceChangeThreshold", req.PriceChangeThreshold)
	setNum("shiftThresholdMultiplier", req.ShiftThresholdMultiplier)
	setNum("minShiftInterval", req.MinShiftInterval)

	var ks []exchange.Kline
	var err error
	if req.Regime != "" {
		ks = backtest.SyntheticKlines(req.Regime, limit, 100, intervalFromString(interval))
	} else {
		ks, err = s.fetchKlines(r.Context(), req.Symbol, interval, limit)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	res, err := backtest.RunStrategy(ks, backtest.StrategySimConfig{
		Strategy: strategyName, Symbol: req.Symbol, Params: params,
		BudgetQuote: req.BudgetQuote, BudgetBase: req.BudgetBase, FeeRate: req.Fee,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res.BarInterval = interval
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) fetchKlines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error) {
	if s.klines == nil {
		return nil, errNoKlines
	}
	return s.klines(ctx, symbol, interval, limit)
}

func intervalFromString(interval string) time.Duration {
	switch interval {
	case "1m":
		return time.Minute
	case "3m":
		return 3 * time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "30m":
		return 30 * time.Minute
	case "4h":
		return 4 * time.Hour
	case "1d":
		return 24 * time.Hour
	default:
		return time.Hour
	}
}

func queryDefault(r *http.Request, key, def string) string {
	if v := r.URL.Query().Get(key); v != "" {
		return v
	}
	return def
}

func queryFloat(r *http.Request, key string, def float64) float64 {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

type botView struct {
	ID          string         `json:"id"`
	RunID       string         `json:"runId"`
	Symbol      string         `json:"symbol"`
	Strategy    string         `json:"strategy"`
	BudgetQuote float64        `json:"budgetQuote"`
	BudgetBase  float64        `json:"budgetBase"`
	Running     bool           `json:"running"`
	Ticks       int64          `json:"ticks"`
	LastError   string         `json:"lastError,omitempty"`
	StatusText  string         `json:"statusText,omitempty"`
	OpenOrders  int            `json:"openOrders"`
	StartedAt   *time.Time     `json:"startedAt,omitempty"`
	LastTickAt  *time.Time     `json:"lastTickAt,omitempty"`
	Telemetry   map[string]any `json:"telemetry,omitempty"`
}

func toView(rec manager.Record) botView {
	st := rec.Bot.Status()
	price := rec.Bot.MarketPrice()
	snap := rec.Ledger.Snapshot(price)
	orders := strategy.OpenOrders(rec.Bot.State())
	position := snap.BaseFree + snap.BaseLocked
	avgEntry := 0.0
	if position > 1e-12 {
		avgEntry = snap.CostBasis / position
	}
	telemetry := rec.Bot.Telemetry()
	telemetry["position"] = position
	telemetry["avgEntry"] = avgEntry
	telemetry["costBasis"] = snap.CostBasis
	telemetry["realizedGross"] = snap.RealizedGross
	telemetry["realizedNet"] = snap.RealizedNet
	telemetry["unrealized"] = snap.Unrealized
	telemetry["fees"] = snap.Fees
	telemetry["netWorth"] = snap.NetWorth
	telemetry["initialWorth"] = rec.Ledger.InitialWorth()
	telemetry["totalPnL"] = snap.NetWorth - rec.Ledger.InitialWorth()
	telemetry["quoteFree"] = snap.QuoteFree
	telemetry["quoteLocked"] = snap.QuoteLocked
	telemetry["baseFree"] = snap.BaseFree
	telemetry["baseLocked"] = snap.BaseLocked
	telemetry["openOrders"] = orders
	telemetry["lastError"] = st.LastError
	telemetry["intervalSeconds"] = rec.Interval.Seconds()
	telemetry["statusText"] = rec.Bot.Describe()
	v := botView{
		ID:          rec.ID,
		RunID:       rec.RunID,
		Symbol:      rec.Symbol,
		Strategy:    rec.Strategy,
		BudgetQuote: rec.BudgetQuote,
		BudgetBase:  rec.BudgetBase,
		Running:     st.Running,
		Ticks:       st.Ticks,
		LastError:   st.LastError,
		StatusText:  rec.Bot.Describe(),
		OpenOrders:  len(orders),
		Telemetry:   telemetry,
	}
	if !st.StartedAt.IsZero() {
		t := st.StartedAt
		v.StartedAt = &t
	}
	if !st.LastTickAt.IsZero() {
		t := st.LastTickAt
		v.LastTickAt = &t
	}
	return v
}

type statusResponse struct {
	Time      time.Time                     `json:"time"`
	Risk      manager.RiskStatus            `json:"risk"`
	Reconcile observability.ReconcileStatus `json:"reconcile"`
	Alerts    []observability.Alert         `json:"alerts"`
	Forward   []observability.ForwardRun    `json:"forward,omitempty"`
}

func (s *Server) buildStatus() statusResponse {
	resp := statusResponse{
		Time: time.Now().UTC(), Risk: s.mgr.Status(),
		Alerts: []observability.Alert{},
	}
	if s.tracker != nil {
		resp.Reconcile = s.tracker.Reconcile()
		resp.Alerts = s.tracker.Alerts(20)
	}
	if s.forward != nil {
		resp.Forward = s.forward.All()
	}
	return resp
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.buildStatus())
}

func parseAnalyticsPeriod(r *http.Request) (period string, from, to time.Time) {
	period = r.URL.Query().Get("period")
	if period == "" {
		period = "day"
	}
	to = time.Now().UTC()
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t
		}
	}
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t
		}
	}
	if from.IsZero() {
		switch period {
		case "day":
			from = time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
		case "week":
			from = to.Add(-7 * 24 * time.Hour)
		case "month":
			from = to.Add(-30 * 24 * time.Hour)
		case "all":
		}
	}
	return period, from, to
}

func (s *Server) handleListTemplates(w http.ResponseWriter, _ *http.Request) {
	list := s.templatesList
	if list == nil {
		list = []templates.Template{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

func (s *Server) handlePutTemplates(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Templates []templates.Template `json:"templates"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := templates.ValidateAll(in.Templates); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	for i := range in.Templates {
		if in.Templates[i].CreatedAt.IsZero() {
			in.Templates[i].CreatedAt = now
		}
		if in.Templates[i].Params == nil {
			in.Templates[i].Params = map[string]any{}
		}
	}
	s.templatesList = in.Templates
	if s.templatesSaver != nil {
		if err := s.templatesSaver(in.Templates); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": s.templatesList})
}

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	out := s.templatesList[:0]
	found := false
	for _, t := range s.templatesList {
		if t.Name == name {
			found = true
			continue
		}
		out = append(out, t)
	}
	if !found {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	s.templatesList = out
	if s.templatesSaver != nil {
		_ = s.templatesSaver(s.templatesList)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": name})
}

func (s *Server) handleApplyTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var tpl *templates.Template
	for i := range s.templatesList {
		if s.templatesList[i].Name == name {
			tpl = &s.templatesList[i]
			break
		}
	}
	if tpl == nil {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	var in struct {
		Symbol      string  `json:"symbol"`
		BudgetQuote float64 `json:"budgetQuote"`
		BudgetBase  float64 `json:"budgetBase"`
		StartPrice  float64 `json:"startPrice"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	symbol := in.Symbol
	if symbol == "" {
		symbol = tpl.Symbol
	}
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required (template has none)")
		return
	}
	bq := in.BudgetQuote
	if bq <= 0 {
		bq = tpl.BudgetQuote
	}
	if bq <= 0 {
		writeError(w, http.StatusBadRequest, "budgetQuote is required")
		return
	}
	bb := in.BudgetBase
	if bb <= 0 {
		bb = tpl.BudgetBase
	}
	price := in.StartPrice
	if price <= 0 {
		if s.price == nil {
			writeError(w, http.StatusBadRequest, "startPrice required")
			return
		}
		p, err := s.price(r.Context(), symbol)
		if err != nil {
			writeError(w, http.StatusBadGateway, "price lookup failed: "+err.Error())
			return
		}
		price = p
	}
	params := map[string]any{}
	for k, v := range tpl.Params {
		params[k] = v
	}
	id, err := s.mgr.Start(r.Context(), manager.StartRequest{
		Symbol: symbol, Strategy: tpl.Strategy, Params: params,
		BudgetQuote: bq, BudgetBase: bb, Interval: 15 * time.Second, StartPrice: price,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("bot.started", withDecisionID(map[string]any{"id": id, "symbol": symbol, "strategy": tpl.Strategy, "template": name}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "template": name})
}

func (s *Server) handlePortfolioAnalytics(w http.ResponseWriter, r *http.Request) {
	if s.analyticsFn == nil {
		writeError(w, http.StatusNotImplemented, "analytics source not configured")
		return
	}
	period, from, to := parseAnalyticsPeriod(r)
	rep, err := s.analyticsFn(r.Context(), period, from, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleGetAutomationRules(w http.ResponseWriter, _ *http.Request) {
	if s.automation == nil {
		writeJSON(w, http.StatusOK, map[string]any{"rules": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": s.automation.Rules()})
}

func (s *Server) handlePutAutomationRules(w http.ResponseWriter, r *http.Request) {
	if s.automation == nil {
		writeError(w, http.StatusNotImplemented, "automation engine not configured")
		return
	}
	var in struct {
		Rules []automation.Rule `json:"rules"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	seen := map[string]bool{}
	for i, rule := range in.Rules {
		if strings.TrimSpace(rule.ID) == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rule[%d] id is required", i))
			return
		}
		if seen[rule.ID] {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("duplicate rule id %q", rule.ID))
			return
		}
		seen[rule.ID] = true
		switch rule.Action {
		case "stop_bots", "pause_bots", "recenter_grid", "halt", "switch_strategy":
		default:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rule %q invalid action %q", rule.ID, rule.Action))
			return
		}
		if rule.Action == "switch_strategy" && rule.TargetStrategy == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("rule %q switch_strategy requires targetStrategy", rule.ID))
			return
		}
	}
	s.automation.SetRules(in.Rules)
	if s.rulesSaver != nil {
		if err := s.rulesSaver(in.Rules); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.publish("automation.rules", withDecisionID(map[string]any{"count": len(in.Rules)}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"rules": in.Rules})
}

func (s *Server) handleEvaluateAutomation(w http.ResponseWriter, r *http.Request) {
	if s.automation == nil {
		writeError(w, http.StatusNotImplemented, "automation engine not configured")
		return
	}
	res := s.automation.Evaluate(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"results": res})
}

func (s *Server) handleAutomationResults(w http.ResponseWriter, _ *http.Request) {
	if s.automation == nil {
		writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": s.automation.Results(100)})
}

func (s *Server) handleAlerts(w http.ResponseWriter, _ *http.Request) {
	if s.tracker == nil {
		writeJSON(w, http.StatusOK, map[string]any{"alerts": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": s.tracker.Alerts(200)})
}

func (s *Server) handleAckAlert(w http.ResponseWriter, r *http.Request) {
	if s.tracker == nil {
		writeError(w, http.StatusNotImplemented, "tracker not configured")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert id")
		return
	}
	var in struct {
		Actor string `json:"actor"`
		Note  string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Actor == "" {
		in.Actor = "api"
	}
	if !s.tracker.Acknowledge(id, in.Actor, in.Note) {
		writeError(w, http.StatusNotFound, "alert not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "acknowledged", "id": id})
}

func (s *Server) handleIgnoreAlert(w http.ResponseWriter, r *http.Request) {
	if s.tracker == nil {
		writeError(w, http.StatusNotImplemented, "tracker not configured")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert id")
		return
	}
	var in struct {
		Actor string `json:"actor"`
		Note  string `json:"note"`
		Until string `json:"until"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Actor == "" {
		in.Actor = "api"
	}
	var until time.Time
	if in.Until != "" {
		until, _ = time.Parse(time.RFC3339, in.Until)
	}
	if !s.tracker.Ignore(id, in.Actor, in.Note, until) {
		writeError(w, http.StatusNotFound, "alert not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "id": id, "until": until})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	st := s.mgr.Status()
	rec := observability.ReconcileStatus{}
	alerts := 0
	if s.tracker != nil {
		rec = s.tracker.Reconcile()
		alerts = len(s.tracker.Alerts(0))
	}
	var b strings.Builder
	writeMetric := func(name, typ, help string, values ...string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
		for _, v := range values {
			b.WriteString(v + "\n")
		}
	}
	bf := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	writeMetric("gullveig_up", "gauge", "Daemon is serving metrics.", "gullveig_up 1")
	writeMetric("gullveig_halted", "gauge", "Kill switch engaged.", "gullveig_halted "+bf(st.Halted))
	writeMetric("gullveig_bots", "gauge", "Active bots.", fmt.Sprintf("gullveig_bots %d", st.Bots))
	writeMetric("gullveig_net_worth", "gauge", "Portfolio net worth.", fmt.Sprintf("gullveig_net_worth %.6f", st.Portfolio.TotalNetWorth))
	writeMetric("gullveig_realized", "gauge", "Portfolio realized PnL.", fmt.Sprintf("gullveig_realized %.6f", st.Portfolio.Realized))
	writeMetric("gullveig_unrealized", "gauge", "Portfolio unrealized PnL.", fmt.Sprintf("gullveig_unrealized %.6f", st.Portfolio.Unrealized))
	writeMetric("gullveig_total_pnl", "gauge", "Portfolio total PnL (net worth - initial worth).", fmt.Sprintf("gullveig_total_pnl %.6f", st.Portfolio.TotalPnL))
	writeMetric("gullveig_fees", "gauge", "Portfolio accumulated fees.", fmt.Sprintf("gullveig_fees %.6f", st.Portfolio.Fees))
	writeMetric("gullveig_reserved_quote", "gauge", "Reserved quote budget.", fmt.Sprintf("gullveig_reserved_quote %.6f", st.ReservedQuote))
	writeMetric("gullveig_available_quote", "gauge", "Available quote budget.", fmt.Sprintf("gullveig_available_quote %.6f", st.AvailableQuote))
	writeMetric("gullveig_drawdown_pct", "gauge", "Current drawdown percent.", fmt.Sprintf("gullveig_drawdown_pct %.6f", st.DrawdownPct))
	writeMetric("gullveig_budget_usage_pct", "gauge", "Reserved quote as percent of total quote.", fmt.Sprintf("gullveig_budget_usage_pct %.6f", st.TotalBudgetPct))
	writeMetric("gullveig_risk_limit_max_bots", "gauge", "Configured maxBots limit.", fmt.Sprintf("gullveig_risk_limit_max_bots %d", st.Limits.MaxBots))
	writeMetric("gullveig_risk_limit_max_drawdown_pct", "gauge", "Configured auto-stop drawdown limit.", fmt.Sprintf("gullveig_risk_limit_max_drawdown_pct %.6f", st.Limits.GlobalMaxDrawdownPct))
	writeMetric("gullveig_reconcile_ok", "gauge", "Latest reconcile status (1=ok).", "gullveig_reconcile_ok "+bf(rec.OK))
	writeMetric("gullveig_reconcile_quote_drift", "gauge", "Latest quote drift actual-expected.", fmt.Sprintf("gullveig_reconcile_quote_drift %.6f", rec.QuoteDrift))
	writeMetric("gullveig_reconcile_base_drift", "gauge", "Latest base drift actual-expected.", fmt.Sprintf("gullveig_reconcile_base_drift %.8f", rec.BaseDrift))
	ts := 0.0
	if !rec.CheckedAt.IsZero() {
		ts = float64(rec.CheckedAt.Unix())
	}
	writeMetric("gullveig_reconcile_checked_timestamp_seconds", "gauge", "Unix time of latest reconcile.", fmt.Sprintf("gullveig_reconcile_checked_timestamp_seconds %.0f", ts))
	writeMetric("gullveig_alerts_recent", "gauge", "Number of retained recent alerts.", fmt.Sprintf("gullveig_alerts_recent %d", alerts))
	if s.forward != nil {
		var lines []string
		for _, run := range s.forward.All() {
			stale := 0
			if run.Stale {
				stale = 1
			}
			label := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(run.Name)
			lines = append(lines, fmt.Sprintf(`gullveig_forward_run_stale{name="%s"} %d`, label, stale))
		}
		writeMetric("gullveig_forward_run_stale", "gauge", "Forward runner summary is stale (1) or fresh (0).", lines...)
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

func clampLimit(r *http.Request, def, max int) int {
	n := queryInt(r, "limit", def)
	if n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	return n
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	if s.audit == nil {
		writeError(w, http.StatusNotImplemented, "audit source not configured")
		return
	}
	data, err := s.audit(clampLimit(r, 100, 1000))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit": data})
}

func (s *Server) handleTrades(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := clampLimit(r, 100, 1000)
	offset := queryInt(r, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	if s.tradesQuery != nil {
		data, err := s.tradesQuery(r.Context(), TradeQuery{
			RunID: q.Get("run_id"), BotID: q.Get("bot"), Symbol: q.Get("symbol"),
			Side: q.Get("side"), From: q.Get("from"), To: q.Get("to"), Limit: limit, Offset: offset,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"trades": data, "limit": limit, "offset": offset})
		return
	}
	if s.trades == nil {
		writeError(w, http.StatusNotImplemented, "trades source not configured")
		return
	}
	bot := q.Get("bot")
	if bot == "" {
		bot = q.Get("run_id")
	}
	data, err := s.trades(bot, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trades": data, "limit": limit, "offset": offset})
}

func (s *Server) handleEquityTotals(w http.ResponseWriter, r *http.Request) {
	limit := clampLimit(r, 500, 5000)
	points := queryInt(r, "points", 0)
	if s.equityTotalsQuery != nil {
		data, err := s.equityTotalsQuery(r.Context(), r.URL.Query().Get("from"), r.URL.Query().Get("to"), limit, points)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"equity": data})
		return
	}
	if s.equityTotals == nil {
		writeError(w, http.StatusNotImplemented, "equity totals source not configured")
		return
	}
	data, err := s.equityTotals(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"equity": data})
}

func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) {
	if s.decisions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"decisions": []any{}})
		return
	}
	data, err := s.decisions(clampLimit(r, 100, 1000))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"decisions": data})
}

func (s *Server) handleForwardList(w http.ResponseWriter, _ *http.Request) {
	if s.forward == nil {
		writeJSON(w, http.StatusOK, map[string]any{"runs": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": s.forward.All()})
}

func (s *Server) handleForwardGet(w http.ResponseWriter, r *http.Request) {
	if s.forward == nil {
		writeError(w, http.StatusNotImplemented, "forward registry not configured")
		return
	}
	run, ok := s.forward.Get(r.PathValue("name"))
	if !ok {
		writeError(w, http.StatusNotFound, "forward run not found")
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleForwardPut(w http.ResponseWriter, r *http.Request) {
	if s.forward == nil {
		writeError(w, http.StatusNotImplemented, "forward registry not configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	name := r.PathValue("name")
	run, err := s.forward.Put(name, body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("forward.updated", map[string]any{"name": name, "updatedAt": run.UpdatedAt})
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "receivedAt": run.ReceivedAt})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
