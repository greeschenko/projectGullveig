package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/watch"
)

func (s *Server) handleListWatchPlans(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeJSON(w, http.StatusOK, map[string]any{"plans": []watch.Plan{}, "results": []watch.Result{}})
		return
	}
	includeDismissed := r.URL.Query().Get("includeDismissed") == "1" || r.URL.Query().Get("all") == "1"
	allPlans := s.watchEngine.Plans()
	plans := make([]watch.Plan, 0, len(allPlans))
	for _, p := range allPlans {
		if !includeDismissed && !p.DismissedAt.IsZero() {
			continue
		}
		plans = append(plans, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plans":   plans,
		"results": s.watchEngine.Results(100),
	})
}

func (s *Server) handleCreateWatchPlan(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeError(w, http.StatusNotImplemented, "watch engine not configured")
		return
	}
	var in watch.Plan
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	p, err := s.watchEngine.CreatePlan(r.Context(), in, "user")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"plan": p})
}

func (s *Server) handleGetWatchPlan(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeError(w, http.StatusNotImplemented, "watch engine not configured")
		return
	}
	id := r.PathValue("id")
	p, ok := s.watchEngine.Plan(id)
	if !ok {
		writeError(w, http.StatusNotFound, "watch plan not found")
		return
	}
	results := []watch.Result{}
	for _, res := range s.watchEngine.Results(100) {
		if res.PlanID == id {
			results = append(results, res)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p, "results": results})
}

func (s *Server) handleUpdateWatchPlan(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeError(w, http.StatusNotImplemented, "watch engine not configured")
		return
	}
	id := r.PathValue("id")
	if _, ok := s.watchEngine.Plan(id); !ok {
		writeError(w, http.StatusNotFound, "watch plan not found")
		return
	}
	var in watch.PatchPlan
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	p, err := s.watchEngine.UpdatePlan(r.Context(), id, in, "user")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p})
}

func (s *Server) handleCancelWatchPlan(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeError(w, http.StatusNotImplemented, "watch engine not configured")
		return
	}
	id := r.PathValue("id")
	if _, ok := s.watchEngine.Plan(id); !ok {
		writeError(w, http.StatusNotFound, "watch plan not found")
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = strings.TrimSpace(r.URL.Query().Get("reason"))
	}
	p, err := s.watchEngine.DismissPlan(r.Context(), id, "user", reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p})
}

func (s *Server) handleStartWatchPlan(w http.ResponseWriter, r *http.Request) {
	if s.watchEngine == nil {
		writeError(w, http.StatusNotImplemented, "watch engine not configured")
		return
	}
	id := r.PathValue("id")
	plan, ok := s.watchEngine.Plan(id)
	if !ok {
		writeError(w, http.StatusNotFound, "watch plan not found")
		return
	}
	var in struct {
		Price float64 `json:"price"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}
	price := in.Price
	if price <= 0 && plan.StartPrice > 0 {
		price = plan.StartPrice
	}
	if price <= 0 && plan.LastSnapshot != nil && plan.LastSnapshot.Price > 0 {
		price = plan.LastSnapshot.Price
	}
	if price <= 0 && s.price != nil {
		if p, err := s.price(r.Context(), plan.Symbol); err == nil {
			price = p
		}
	}
	p, err := s.watchEngine.StartPlan(r.Context(), id, "user", price)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "plan": p})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p})
}

func (s *Server) handleAgentReviewStatus(w http.ResponseWriter, r *http.Request) {
	if s.reviewSched == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"running": false,
			"settings": watch.ReviewSettings{
				Enabled: false, IntervalSeconds: int(watch.DefaultReviewInterval / time.Second), MaxPerDay: watch.DefaultReviewMaxDay,
			},
			"history": []watch.ReviewRecord{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.reviewSched.Status(r.Context()))
}

func (s *Server) handlePutAgentReviewSettings(w http.ResponseWriter, r *http.Request) {
	if s.reviewSched == nil {
		writeError(w, http.StatusNotImplemented, "review scheduler not configured")
		return
	}
	var in watch.ReviewSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	settings := s.reviewSched.SetSettings(in)
	s.publish("agent.review_settings", withDecisionID(map[string]any{
		"enabled": settings.Enabled, "intervalSeconds": settings.IntervalSeconds, "maxPerDay": settings.MaxPerDay,
	}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings, "status": s.reviewSched.Status(r.Context())})
}

// handleStopAgentReview stops the active chat/review run (automatic review or
// manual prompt) in the shared session.
func (s *Server) handleStopAgentReview(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeError(w, http.StatusNotImplemented, "chat is not configured")
		return
	}
	active := s.chatSvc.ActiveRun() != nil
	if err := s.chatSvc.Stop(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.publish("agent.review_stop_requested", withDecisionID(map[string]any{"active": active}, decisionIDFromRequest(r)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": active})
}

func (s *Server) handleRunAgentReview(w http.ResponseWriter, r *http.Request) {
	if s.reviewSched == nil {
		writeError(w, http.StatusNotImplemented, "review scheduler not configured")
		return
	}
	wait := r.URL.Query().Get("wait")
	if wait == "1" || strings.EqualFold(wait, "true") {
		rec, err := s.reviewSched.RunNow(r.Context())
		if errors.Is(err, watch.ErrReviewBusy) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "record": rec})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "record": rec})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "done", "record": rec})
		return
	}
	s.publish("agent.review_requested", withDecisionID(map[string]any{}, decisionIDFromRequest(r)))
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Minute)
		defer cancel()
		_, _ = s.reviewSched.RunNow(ctx)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "started"})
}

// handleWatchLog returns the structured watcher/scheduler log (newest first).
func (s *Server) handleWatchLog(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var entries []watch.LogEntry
	if s.watchLog != nil {
		entries = s.watchLog.Entries(limit, r.URL.Query().Get("planId"), r.URL.Query().Get("event"))
	}
	if entries == nil {
		entries = []watch.LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
