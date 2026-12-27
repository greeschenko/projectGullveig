package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/portfolio"
)

// SetPortfolio attaches the portfolio statistics/baseline service.
func (s *Server) SetPortfolio(svc *portfolio.Service) { s.portfolio = svc }

func (s *Server) currentPortfolioSnapshot() portfolio.Snapshot {
	st := s.mgr.Status()
	return portfolio.FromGlobalEquity(st.GlobalEquity, time.Now().UTC())
}

func (s *Server) handlePortfolioStats(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeError(w, http.StatusNotImplemented, "portfolio statistics not configured")
		return
	}
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	if period == "" {
		period = "all"
	}
	stats, err := s.portfolio.Stats(s.currentPortfolioSnapshot(), period)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handlePortfolioEquity(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeError(w, http.StatusNotImplemented, "portfolio statistics not configured")
		return
	}
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	if period == "" {
		period = "all"
	}
	stats, err := s.portfolio.Stats(s.currentPortfolioSnapshot(), period)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"period": stats.Period, "from": stats.PeriodFrom, "to": stats.AsOf,
		"baseline": stats.Baseline, "points": stats.Points,
	})
}

func (s *Server) handlePortfolioBaselineGet(w http.ResponseWriter, _ *http.Request) {
	if s.portfolio == nil {
		writeJSON(w, http.StatusOK, map[string]any{"baseline": nil})
		return
	}
	if b, ok := s.portfolio.Baseline(); ok {
		writeJSON(w, http.StatusOK, map[string]any{"baseline": b})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"baseline": nil})
}

func (s *Server) handlePortfolioBaselinePut(w http.ResponseWriter, r *http.Request) {
	if s.portfolio == nil {
		writeError(w, http.StatusNotImplemented, "portfolio statistics not configured")
		return
	}
	var in struct {
		Equity    float64 `json:"equity"`
		StartedAt string  `json:"startedAt"`
		Note      string  `json:"note"`
		Rebase    bool    `json:"rebase"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	actor := strings.TrimSpace(r.Header.Get("X-Actor"))
	if actor == "" {
		actor = "api"
	}
	var b portfolio.Baseline
	var err error
	if in.Rebase {
		b, err = s.portfolio.Rebase(actor, strings.TrimSpace(in.Note))
	} else {
		var started time.Time
		if strings.TrimSpace(in.StartedAt) != "" {
			started, err = time.Parse(time.RFC3339, strings.TrimSpace(in.StartedAt))
			if err != nil {
				writeError(w, http.StatusBadRequest, "startedAt must be RFC3339: "+err.Error())
				return
			}
		}
		b, err = s.portfolio.SetBaseline(in.Equity, started, strings.TrimSpace(in.Note), actor)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.publish("portfolio.baseline", withDecisionID(map[string]any{
		"equity": b.Equity, "startedAt": b.StartedAt, "source": b.Source, "note": b.Note,
	}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"baseline": b})
}
