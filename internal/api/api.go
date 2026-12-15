package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/news"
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
	QuoteExpected float64 `json:"quoteExpected"`
	QuoteActual   float64 `json:"quoteActual"`
	BaseExpected  float64 `json:"baseExpected"`
	BaseActual    float64 `json:"baseActual"`
}

// ReconcileFunc computes a reconciliation snapshot.
type ReconcileFunc func(ctx context.Context) (Reconcile, error)

// NewsFunc returns an aggregated news sentiment summary.
type NewsFunc func(ctx context.Context, symbol string, windowHours int) (news.Summary, error)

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
	mux.HandleFunc("POST /emergency-stop", s.handleEmergencyStop)
	mux.HandleFunc("POST /resume", s.handleResume)
	mux.HandleFunc("POST /agent/decision", s.handleAgentDecision)
	mux.HandleFunc("GET /symbols", s.handleSymbols)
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
	s.publish("bot.started", map[string]any{"id": id, "symbol": req.Symbol, "strategy": req.Strategy})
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
	s.publish("bot.stopped", map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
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
	s.publish("risk.emergency_stop", map[string]any{})
	writeJSON(w, http.StatusOK, map[string]any{"status": "stopped"})
}

// handleResume disengages the kill switch so new bots may start.
func (s *Server) handleResume(w http.ResponseWriter, _ *http.Request) {
	s.mgr.Resume()
	s.publish("risk.resume", map[string]any{})
	writeJSON(w, http.StatusOK, map[string]any{"status": "resumed"})
}

type decisionRequest struct {
	Summary   string `json:"summary"`
	Rationale string `json:"rationale"`
	Action    string `json:"action"`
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
	s.publish("agent.action", map[string]any{
		"summary":   d.Summary,
		"rationale": d.Rationale,
		"action":    d.Action,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "recorded"})
}

func (s *Server) handleSymbols(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"symbols": s.symbols})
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
	s.publish("settings.risk", map[string]any{})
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
	s.publish("bot.updated", map[string]any{"id": id})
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
	Symbol      string  `json:"symbol"`
	Interval    string  `json:"interval"`
	Limit       int     `json:"limit"`
	PriceRange  float64 `json:"priceRange"`
	GridSize    int     `json:"gridSize"`
	TradeAmount float64 `json:"tradeAmount"`
	Fee         float64 `json:"fee"`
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
	closes := make([]float64, len(ks))
	for i, k := range ks {
		closes[i] = k.Close
	}
	res := backtest.Run(closes, backtest.Config{
		PriceRange:  req.PriceRange,
		GridSize:    req.GridSize,
		TradeAmount: req.TradeAmount,
		FeeRate:     req.Fee,
	})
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
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
