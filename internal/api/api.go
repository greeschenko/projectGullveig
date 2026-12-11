package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/manager"
)

// PriceFunc resolves a symbol's current price (used when a start request omits
// startPrice). May be nil for tests that always provide startPrice.
type PriceFunc func(ctx context.Context, symbol string) (float64, error)

// Server exposes the control plane over HTTP.
type Server struct {
	mgr   *manager.Manager
	price PriceFunc
	bus   *events.Bus
}

func New(mgr *manager.Manager, price PriceFunc) *Server {
	return &Server{mgr: mgr, price: price}
}

// SetBus attaches an event bus for live updates.
func (s *Server) SetBus(bus *events.Bus) { s.bus = bus }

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
	if err := s.mgr.Stop(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	s.publish("bot.stopped", map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEmergencyStop(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.EmergencyStop(r.Context()); err != nil {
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
