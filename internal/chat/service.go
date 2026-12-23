package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrUnavailable = errors.New("chat is unavailable")
	ErrBusy        = errors.New("a reply is already in progress")
	ErrInterrupted = errors.New("run interrupted")
)

const (
	maxChatRuns           = 60
	scheduledPromptPrefix = "[SCHEDULED AGENT REVIEW"
)

// RunRequest describes one execution in the shared persistent chat session.
type RunRequest struct {
	Source  string
	Trigger string
	PlanIDs []string
	Text    string
	Emit    func(Event)
	OnStart func(Run)
}

// Service is the application boundary for the embedded chat: one persistent
// session per workspace and a single in-flight prompt shared by manual chat
// and scheduled autonomous reviews.
type Service struct {
	backend Backend
	prompt  sync.Mutex

	runMu             sync.Mutex
	seq               int
	active            *Run
	activeInterrupted bool
	runs              []Run
	subs              map[int]chan Event
	nextSub           int
	saver             func([]Run) error
	now               func() time.Time
}

// NewService creates a chat service (backend may be nil for disabled chat).
func NewService(backend Backend) *Service {
	return &Service{backend: backend, subs: map[int]chan Event{}, now: time.Now}
}

// SetNow overrides the clock (tests).
func (s *Service) SetNow(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// SetRunSaver persists recent run metadata (model/source/session) for reloads.
func (s *Service) SetRunSaver(fn func([]Run) error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.saver = fn
}

// LoadRunsJSON restores persisted run metadata. Missing/invalid history is not
// fatal; callers may log the returned error.
func (s *Service) LoadRunsJSON(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var runs []Run
	if err := json.Unmarshal([]byte(raw), &runs); err != nil {
		return err
	}
	if len(runs) > maxChatRuns {
		runs = runs[len(runs)-maxChatRuns:]
	}
	s.runMu.Lock()
	s.runs = runs
	s.runMu.Unlock()
	return nil
}

func (s *Service) copyRunsLocked() []Run {
	out := make([]Run, len(s.runs))
	for i := range s.runs {
		out[i] = copyRun(s.runs[i])
	}
	return out
}

// Runs returns recent run metadata, newest first.
func (s *Service) Runs() []Run {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	out := make([]Run, 0, len(s.runs))
	for i := len(s.runs) - 1; i >= 0; i-- {
		out = append(out, copyRun(s.runs[i]))
	}
	return out
}

// ActiveRun returns the currently executing run, if any.
func (s *Service) ActiveRun() *Run {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.active == nil {
		return nil
	}
	cp := copyRun(*s.active)
	return &cp
}

func (s *Service) persistRuns(runs []Run) {
	s.runMu.Lock()
	saver := s.saver
	s.runMu.Unlock()
	if saver != nil {
		_ = saver(runs)
	}
}

func (s *Service) publish(ev Event) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe returns a stream of chat run events for all sources (manual and
// automatic). Publishing never blocks: slow subscribers drop events.
func (s *Service) Subscribe() (<-chan Event, func()) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.subs == nil {
		s.subs = map[int]chan Event{}
	}
	id := s.nextSub
	s.nextSub++
	ch := make(chan Event, 128)
	s.subs[id] = ch
	return ch, func() {
		s.runMu.Lock()
		defer s.runMu.Unlock()
		if c, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(c)
		}
	}
}

func (s *Service) Status(ctx context.Context) (*Status, error) {
	if s == nil || s.backend == nil {
		return &Status{Available: false, Reason: "chat backend is not configured"}, nil
	}
	st, err := s.backend.Status(ctx)
	if st == nil {
		st = &Status{Available: false, Reason: "chat status unavailable"}
	}
	out := *st
	if active := s.ActiveRun(); active != nil {
		out.ActiveRun = active
	}
	return &out, err
}

func (s *Service) Bootstrap(ctx context.Context) (*Bootstrap, error) {
	out := &Bootstrap{Models: []Model{}, Messages: []Message{}}
	if s == nil || s.backend == nil {
		out.Status = Status{Available: false, Reason: "chat backend is not configured"}
		return out, nil
	}
	status, err := s.backend.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status == nil {
		status = &Status{Available: false, Reason: "chat status unavailable"}
	}
	out.Status = *status
	if active := s.ActiveRun(); active != nil {
		out.Status.ActiveRun = active
	}
	if !status.Available {
		return out, nil
	}
	sess, err := s.backend.EnsureSession(ctx)
	if err != nil {
		return nil, err
	}
	out.Session = sess
	models, current, err := s.backend.Models(ctx)
	if err != nil {
		return nil, err
	}
	out.Models = models
	out.Model = current
	if out.Model == nil && sess != nil {
		out.Model = sess.Model
	}
	msgs, err := s.backend.Messages(ctx)
	if err != nil {
		return nil, err
	}
	if msgs != nil {
		out.Messages = s.annotateMessages(msgs)
	}
	out.Runs = s.Runs()
	return out, nil
}

func (s *Service) ComposePrompt(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("message text is required")
	}
	return text, nil
}

// Prompt streams one manual prompt through the backend behind a single-flight
// lock. It keeps the legacy backend event stream shape (delta/tool/etc).
func (s *Service) Prompt(ctx context.Context, text string, emit func(Event)) error {
	_, err := s.Run(ctx, RunRequest{
		Source: RunSourceUser,
		Text:   text,
		Emit: func(ev Event) {
			switch ev.Type {
			case "run_started", "run_finished", "stopped":
				return
			}
			if emit != nil {
				emit(ev)
			}
		},
	})
	return err
}

func copyModelRef(ref *ModelRef) *ModelRef {
	if ref == nil {
		return nil
	}
	cp := *ref
	return &cp
}

func copyRun(r Run) Run {
	out := r
	out.Model = copyModelRef(r.Model)
	if r.PlanIDs != nil {
		out.PlanIDs = append([]string(nil), r.PlanIDs...)
	}
	if r.Tools != nil {
		out.Tools = append([]Tool(nil), r.Tools...)
	}
	return out
}

func upsertRunTool(list *[]Tool, tool Tool) {
	if tool.ID == "" {
		return
	}
	status := tool.Status
	if status == "" {
		status = "running"
	}
	for i := range *list {
		if (*list)[i].ID == tool.ID {
			if tool.Name != "" {
				(*list)[i].Name = tool.Name
			}
			(*list)[i].Status = status
			return
		}
	}
	*list = append(*list, Tool{ID: tool.ID, Name: tool.Name, Status: status})
}

func (s *Service) resolveModel(ctx context.Context) (*ModelRef, string) {
	models, current, err := s.backend.Models(ctx)
	if err != nil || current == nil {
		return nil, ""
	}
	ref := *current
	name := ""
	for _, m := range models {
		if m.ID == ref.ID && m.ProviderID == ref.ProviderID {
			name = m.Name
			break
		}
	}
	if name == "" {
		for _, m := range models {
			if m.ModelID == ref.ID && (ref.ProviderID == "" || m.ProviderID == ref.ProviderID) {
				name = m.Name
				break
			}
		}
	}
	return &ref, name
}

// Run executes one persistent-session execution (manual chat or scheduled
// review), captures its session/model snapshot, streams normalized events to
// local emit and global subscribers, and records history. It is single-flight
// across all sources.
func (s *Service) Run(ctx context.Context, req RunRequest) (Run, error) {
	if s == nil || s.backend == nil {
		return Run{}, fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	if !s.prompt.TryLock() {
		return Run{}, fmt.Errorf("%w", ErrBusy)
	}
	defer s.prompt.Unlock()

	source := req.Source
	if source == "" {
		source = RunSourceUser
	}
	sessionID := ""
	if sess, err := s.backend.EnsureSession(ctx); err == nil && sess != nil {
		sessionID = sess.ID
	}
	model, modelName := s.resolveModel(ctx)
	now := s.now().UTC()

	s.runMu.Lock()
	s.seq++
	id := fmt.Sprintf("cr-%d-%d", now.UnixNano(), s.seq)
	run := Run{
		ID: id, Source: source, Trigger: req.Trigger, SessionID: sessionID,
		Model: model, ModelName: modelName,
		PlanIDs:   append([]string(nil), req.PlanIDs...),
		StartedAt: now, Status: RunStatusRunning,
	}
	s.active = &run
	s.activeInterrupted = false
	s.runMu.Unlock()

	startCopy := copyRun(run)
	s.publish(Event{Type: "run_started", RunID: startCopy.ID, Run: &startCopy})
	if req.Emit != nil {
		req.Emit(Event{Type: "run_started", RunID: startCopy.ID, Run: &startCopy})
	}
	if req.OnStart != nil {
		req.OnStart(copyRun(startCopy))
	}

	var emitMu sync.Mutex
	sawError := ""
	wrapped := func(ev Event) {
		ev.RunID = run.ID
		s.runMu.Lock()
		interrupted := s.activeInterrupted
		if s.active != nil && s.active.ID == run.ID {
			switch ev.Type {
			case "delta":
				s.active.Text += ev.Text
			case "tool":
				if ev.Tool != nil {
					upsertRunTool(&s.active.Tools, *ev.Tool)
				}
			}
		}
		s.runMu.Unlock()

		if ev.Type == "error" {
			emitMu.Lock()
			if sawError == "" {
				sawError = ev.Error
			}
			emitMu.Unlock()
		}
		if interrupted && ev.Type == "error" && strings.Contains(strings.ToLower(ev.Error), "interrupt") {
			ev = Event{Type: "stopped", RunID: run.ID}
		}
		s.publish(ev)
		if req.Emit != nil {
			req.Emit(ev)
		}
	}

	err := s.backend.Prompt(ctx, req.Text, wrapped)

	s.runMu.Lock()
	interrupted := s.activeInterrupted
	s.runMu.Unlock()
	emitMu.Lock()
	lastErr := sawError
	emitMu.Unlock()

	status := RunStatusDone
	errMsg := ""
	switch {
	case interrupted || errors.Is(err, ErrInterrupted):
		status = RunStatusStopped
	case err != nil:
		status = RunStatusError
		errMsg = err.Error()
	case lastErr != "":
		status = RunStatusError
		errMsg = lastErr
	}
	finished := s.now().UTC()

	s.runMu.Lock()
	if s.active != nil && s.active.ID == run.ID {
		s.active.Status = status
		s.active.FinishedAt = finished
		s.active.Error = errMsg
		run = copyRun(*s.active)
		s.active = nil
		s.activeInterrupted = false
	} else {
		run.Status = status
		run.FinishedAt = finished
		run.Error = errMsg
	}
	s.runs = append(s.runs, copyRun(run))
	if len(s.runs) > maxChatRuns {
		s.runs = append([]Run(nil), s.runs[len(s.runs)-maxChatRuns:]...)
	}
	history := s.copyRunsLocked()
	s.runMu.Unlock()
	s.persistRuns(history)

	fin := copyRun(run)
	s.publish(Event{Type: "run_finished", RunID: fin.ID, Run: &fin})
	if req.Emit != nil {
		req.Emit(Event{Type: "run_finished", RunID: fin.ID, Run: &fin})
	}
	switch status {
	case RunStatusStopped:
		return fin, ErrInterrupted
	case RunStatusError:
		if err != nil {
			return fin, err
		}
		return fin, errors.New(errMsg)
	default:
		return fin, nil
	}
}

func (s *Service) Stop(ctx context.Context) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	s.runMu.Lock()
	activeID := ""
	if s.active != nil && s.active.Status == RunStatusRunning {
		activeID = s.active.ID
		s.activeInterrupted = true
	}
	s.runMu.Unlock()
	if err := s.backend.Interrupt(ctx); err != nil {
		s.runMu.Lock()
		if s.active != nil && s.active.ID == activeID {
			s.activeInterrupted = false
		}
		s.runMu.Unlock()
		return err
	}
	return nil
}

func (s *Service) SetModel(ctx context.Context, ref ModelRef) (*ModelRef, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	if ref.ID == "" || ref.ProviderID == "" {
		return nil, fmt.Errorf("model id and provider_id are required")
	}
	if err := s.backend.SetModel(ctx, ref); err != nil {
		return nil, err
	}
	return &ref, nil
}

// Reset starts a fresh chat session when the backend supports it.
func (s *Service) Reset(ctx context.Context) (*Session, error) {
	if s == nil || s.backend == nil {
		return nil, fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	r, ok := s.backend.(SessionResetter)
	if !ok {
		return nil, fmt.Errorf("chat backend does not support starting a new session")
	}
	return r.ResetSession(ctx)
}

func (s *Service) ReplyPermission(ctx context.Context, requestID, decision string) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	if requestID == "" {
		return fmt.Errorf("permission request id is required")
	}
	switch decision {
	case "once", "always", "reject":
	default:
		return fmt.Errorf("decision must be once, always or reject")
	}
	return s.backend.ReplyPermission(ctx, requestID, decision)
}

func copyMessage(m Message) Message {
	out := m
	if m.Tools != nil {
		out.Tools = append([]Tool(nil), m.Tools...)
	}
	if m.Parts != nil {
		out.Parts = make([]MessagePart, len(m.Parts))
		for i, p := range m.Parts {
			out.Parts[i] = p
			if p.Tool != nil {
				t := *p.Tool
				out.Parts[i].Tool = &t
			}
		}
	}
	out.Model = copyModelRef(m.Model)
	return out
}

func isScheduledPrompt(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), scheduledPromptPrefix)
}

func parseScheduledPrompt(text string) (trigger, source string) {
	trimmed := strings.TrimSpace(text)
	first := trimmed
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	if idx := strings.Index(first, "trigger="); idx >= 0 {
		rest := first[idx+len("trigger="):]
		if end := strings.IndexAny(rest, ", \r\n]"); end >= 0 {
			rest = rest[:end]
		}
		trigger = strings.TrimSpace(rest)
	}
	switch trigger {
	case "schedule":
		source = RunSourceScheduledReview
	case "watch_ready":
		source = RunSourceWatchReadyReview
	case "manual":
		source = RunSourceManualReview
	default:
		source = RunSourceScheduledReview
	}
	return trigger, source
}

func messageTime(created int64) time.Time {
	if created <= 0 {
		return time.Time{}
	}
	if created > 1e11 {
		return time.UnixMilli(created).UTC()
	}
	return time.Unix(created, 0).UTC()
}

func runMatchesMessageTime(r Run, msgTime time.Time) bool {
	if msgTime.IsZero() || r.StartedAt.IsZero() {
		return true
	}
	start := r.StartedAt.Add(-2 * time.Minute)
	end := r.FinishedAt
	if end.IsZero() {
		end = r.StartedAt
	}
	end = end.Add(10 * time.Minute)
	return !msgTime.Before(start) && !msgTime.After(end)
}

func matchRun(runs []Run, used []bool, source, trigger string, msgTime time.Time) int {
	for i, r := range runs {
		if used[i] || r.Source != source {
			continue
		}
		if source != RunSourceUser && trigger != "" && r.Trigger != "" && r.Trigger != trigger {
			continue
		}
		if !runMatchesMessageTime(r, msgTime) {
			continue
		}
		return i
	}
	return -1
}

// annotateMessages labels scheduled review prompts and replies with the run
// metadata (source/trigger/model/session) without changing backend storage.
func (s *Service) annotateMessages(msgs []Message) []Message {
	s.runMu.Lock()
	runs := s.copyRunsLocked()
	s.runMu.Unlock()
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].StartedAt.Before(runs[j].StartedAt) })
	used := make([]bool, len(runs))
	out := make([]Message, len(msgs))
	var current *Run
	for i := range msgs {
		m := copyMessage(msgs[i])
		msgTime := messageTime(m.CreatedAt)
		switch {
		case m.Role == "user" && isScheduledPrompt(m.Text):
			trigger, source := parseScheduledPrompt(m.Text)
			idx := matchRun(runs, used, source, trigger, msgTime)
			if idx >= 0 {
				used[idx] = true
				r := runs[idx]
				current = &r
				m.Source = r.Source
				m.Trigger = r.Trigger
				if m.Trigger == "" {
					m.Trigger = trigger
				}
				m.RunID = r.ID
				m.SessionID = r.SessionID
				m.Model = copyModelRef(r.Model)
				m.ModelName = r.ModelName
				m.Status = r.Status
			} else {
				current = nil
				m.Source = source
				m.Trigger = trigger
			}
		case m.Role == "user":
			current = nil
			if idx := matchRun(runs, used, RunSourceUser, "", msgTime); idx >= 0 {
				used[idx] = true
				r := runs[idx]
				current = &r
			}
		case m.Role == "assistant":
			if current != nil {
				m.RunID = current.ID
				m.SessionID = current.SessionID
				m.Model = copyModelRef(current.Model)
				m.ModelName = current.ModelName
			}
		}
		out[i] = m
	}
	return out
}
