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

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/strategy"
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
)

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

	settingsSaver func(manager.RiskLimits) error
	reconcile     ReconcileFunc
	news          NewsFunc
	tracker       *observability.Tracker
	forward       *observability.ForwardRegistry
	audit         AuditFunc
	trades        TradesFunc
	equityTotals  EquityTotalsFunc
	decisions     DecisionsFunc
	decisionSaver DecisionSaver
	agentActions  AgentActionsFunc
	actionSaver   AgentActionSaver
	chatSvc       *chat.Service
	strategies    StrategiesFunc
}

func New(mgr *manager.Manager, price PriceFunc) *Server {
	return &Server{mgr: mgr, price: price}
}

// SetBus attaches an event bus for live updates.
func (s *Server) SetBus(bus *events.Bus) { s.bus = bus }

// SetKlines attaches a candle source for analytics/backtests.
func (s *Server) SetKlines(f KlinesFunc) { s.klines = f }

// SetSymbols sets the tradable symbol whitelist.
func (s *Server) SetSymbols(syms []string) { s.symbols = syms }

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
	mux.HandleFunc("GET /bots", s.handleListBots)
	mux.HandleFunc("POST /bots", s.handleStartBot)
	mux.HandleFunc("GET /bots/{id}", s.handleGetBot)
	mux.HandleFunc("DELETE /bots/{id}", s.handleStopBot)
	mux.HandleFunc("POST /bots/{id}/recenter", s.handleRecenterBot)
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
	mux.HandleFunc("PATCH /bots/{id}", s.handleUpdateBot)
	mux.HandleFunc("GET /portfolio", s.handlePortfolio)
	mux.HandleFunc("GET /pnl", s.handlePnL)
	mux.HandleFunc("GET /settings/risk", s.handleGetRisk)
	mux.HandleFunc("PUT /settings/risk", s.handlePutRisk)
	mux.HandleFunc("GET /bots/{id}/equity", s.handleBotEquity)
	mux.HandleFunc("GET /reconcile", s.handleReconcile)
	mux.HandleFunc("GET /status", s.handleStatus)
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
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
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

type startRequest struct {
	Symbol          string         `json:"symbol"`
	Strategy        string         `json:"strategy"`
	Params          map[string]any `json:"params"`
	BudgetQuote     float64        `json:"budgetQuote"`
	BudgetBase      float64        `json:"budgetBase"`
	IntervalSeconds float64        `json:"intervalSeconds"`
	StartPrice      float64        `json:"startPrice"`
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
func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	s.mgr.Resume()
	s.publish("risk.resume", withDecisionID(map[string]any{}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"status": "resumed"})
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
		"unrealized":    p.Unrealized,
		"totalNetWorth": p.TotalNetWorth,
	})
}

func (s *Server) handleGetRisk(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Limits())
}

func (s *Server) handleBotEquity(w http.ResponseWriter, r *http.Request) {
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
	s.mgr.SetLimits(l)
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
	if err := s.mgr.Update(r.Context(), id, req.Params, price, interval); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("bot.updated", withDecisionID(map[string]any{"id": id}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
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
	Symbol                   string  `json:"symbol"`
	Interval                 string  `json:"interval"`
	Limit                    int     `json:"limit"`
	PriceRange               float64 `json:"priceRange"`
	GridSize                 int     `json:"gridSize"`
	TradeAmount              float64 `json:"tradeAmount"`
	Fee                      float64 `json:"fee"`
	MaxLoss                  float64 `json:"maxLoss"`
	MaxLossPct               float64 `json:"maxLossPct"`
	MaxShifts                int     `json:"maxShifts"`
	PauseDuration            float64 `json:"pauseDuration"`
	PriceChangeThreshold     float64 `json:"priceChangeThreshold"`
	ShiftThresholdMultiplier float64 `json:"shiftThresholdMultiplier"`
	MinShiftInterval         float64 `json:"minShiftInterval"`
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
	ks, err := s.fetchKlines(r.Context(), req.Symbol, interval, limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	res, err := backtest.RunGridResult(ks, backtest.SimConfig{
		PriceRange:  req.PriceRange,
		GridSize:    req.GridSize,
		TradeAmount: req.TradeAmount,
		FeeRate:     req.Fee,
		BudgetQuote: 10000, BudgetBase: 1,
		Protection: strategy.GridProtection{
			MaxLoss:                  req.MaxLoss,
			MaxLossPct:               req.MaxLossPct,
			MaxShifts:                req.MaxShifts,
			PauseDuration:            time.Duration(req.PauseDuration * float64(time.Second)),
			PriceChangeThreshold:     req.PriceChangeThreshold,
			ShiftThresholdMultiplier: req.ShiftThresholdMultiplier,
			MinShiftInterval:         time.Duration(req.MinShiftInterval * float64(time.Second)),
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) fetchKlines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error) {
	if s.klines == nil {
		return nil, errNoKlines
	}
	return s.klines(ctx, symbol, interval, limit)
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
	ID          string  `json:"id"`
	Symbol      string  `json:"symbol"`
	Strategy    string  `json:"strategy"`
	BudgetQuote float64 `json:"budgetQuote"`
	BudgetBase  float64 `json:"budgetBase"`
	Running     bool    `json:"running"`
	Ticks       int64   `json:"ticks"`
	LastError   string  `json:"lastError,omitempty"`
	StatusText  string  `json:"statusText,omitempty"`
	OpenOrders  int     `json:"openOrders"`
}

func toView(rec manager.Record) botView {
	st := rec.Bot.Status()
	return botView{
		ID:          rec.ID,
		Symbol:      rec.Symbol,
		Strategy:    rec.Strategy,
		BudgetQuote: rec.BudgetQuote,
		BudgetBase:  rec.BudgetBase,
		Running:     st.Running,
		Ticks:       st.Ticks,
		LastError:   st.LastError,
		StatusText:  rec.Bot.Describe(),
		OpenOrders:  len(strategy.OpenOrders(rec.Bot.State())),
	}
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
	if s.trades == nil {
		writeError(w, http.StatusNotImplemented, "trades source not configured")
		return
	}
	data, err := s.trades(r.URL.Query().Get("bot"), clampLimit(r, 100, 1000))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trades": data})
}

func (s *Server) handleEquityTotals(w http.ResponseWriter, r *http.Request) {
	if s.equityTotals == nil {
		writeError(w, http.StatusNotImplemented, "equity totals source not configured")
		return
	}
	data, err := s.equityTotals(clampLimit(r, 500, 5000))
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
