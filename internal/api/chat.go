package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"greeschenko/projectGullveig/internal/chat"
)

// SetChat attaches the embedded chat service.
func (s *Server) SetChat(svc *chat.Service) { s.chatSvc = svc }

func (s *Server) handleChatStatus(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeJSON(w, http.StatusOK, chat.Status{Available: false, Reason: "chat backend is not configured"})
		return
	}
	st, err := s.chatSvc.Status(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleChatBootstrap(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeJSON(w, http.StatusOK, chat.Bootstrap{
			Status: chat.Status{Available: false, Reason: "chat backend is not configured"},
			Models: []chat.Model{}, Messages: []chat.Message{},
		})
		return
	}
	out, err := s.chatSvc.Bootstrap(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if s.chatSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not configured")
		return
	}
	text, err := s.chatSvc.ComposePrompt(in.Text)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := s.chatSvc.Status(r.Context())
	if err != nil || st == nil || !st.Available {
		reason := "chat is unavailable"
		if err != nil {
			reason = err.Error()
		} else if st != nil && st.Reason != "" {
			reason = st.Reason
		}
		writeError(w, http.StatusServiceUnavailable, reason)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	err = func() error {
		_, runErr := s.chatSvc.Run(r.Context(), chat.RunRequest{
			Source: chat.RunSourceUser, Text: text,
			Emit: func(ev chat.Event) {
				payload, err := json.Marshal(ev)
				if err != nil {
					return
				}
				if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload); err != nil {
					return
				}
				flusher.Flush()
			},
		})
		return runErr
	}()
	if err != nil && r.Context().Err() == nil && !errors.Is(err, chat.ErrInterrupted) {
		evType := "error"
		payload, _ := json.Marshal(chat.Event{Type: evType, Error: err.Error()})
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evType, payload)
		flusher.Flush()
	}
}

// handleChatEvents streams live chat/agent run events for all sources,
// including scheduled/automatic reviews, to the chat panel.
func (s *Server) handleChatEvents(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeError(w, http.StatusNotImplemented, "chat is not configured")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ch, unsub := s.chatSvc.Subscribe()
	defer unsub()

	writeEvent := func(ev chat.Event) bool {
		payload, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if active := s.chatSvc.ActiveRun(); active != nil {
		if !writeEvent(chat.Event{Type: "run_state", RunID: active.ID, Run: active}) {
			return
		}
	}
	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !writeEvent(ev) {
				return
			}
		case <-keep.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// handleChatRuns returns the active chat run and recent run metadata (source,
// session id, pinned model, status).
func (s *Server) handleChatRuns(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"active": nil, "runs": []chat.Run{}})
		return
	}
	var active any
	if a := s.chatSvc.ActiveRun(); a != nil {
		active = a
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": active, "runs": s.chatSvc.Runs()})
}

func (s *Server) handleChatStop(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not configured")
		return
	}
	if err := s.chatSvc.Stop(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleChatReset(w http.ResponseWriter, r *http.Request) {
	if s.chatSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not configured")
		return
	}
	sess, err := s.chatSvc.Reset(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": sess})
}

func (s *Server) handleChatModel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID         string `json:"id"`
		ProviderID string `json:"provider_id"`
		Variant    string `json:"variant"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if s.chatSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not configured")
		return
	}
	ref, err := s.chatSvc.SetModel(r.Context(), chat.ModelRef{ID: in.ID, ProviderID: in.ProviderID, Variant: in.Variant})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"model": ref})
}

func (s *Server) handleChatPermission(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if s.chatSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not configured")
		return
	}
	if err := s.chatSvc.ReplyPermission(r.Context(), r.PathValue("requestID"), in.Decision); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
