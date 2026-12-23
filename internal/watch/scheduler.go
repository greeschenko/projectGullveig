package watch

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

// Review scheduler defaults. Reviews are intentionally rare: triggering the
// LLM every few seconds would be expensive and noisy. The deterministic watcher
// handles the market in between; the scheduler only asks the agent to decide
// periodically or when a watch plan becomes ready.
const (
	DefaultReviewInterval = 15 * time.Minute
	MinReviewInterval     = 5 * time.Minute
	MaxReviewInterval     = 6 * time.Hour
	DefaultReviewMaxDay   = 96
	DefaultEventMinGap    = 60 * time.Second
	DefaultRetryCooldown  = 5 * time.Minute
	maxReviewHistory      = 20
)

// ErrReviewBusy is returned when a review is already running.
var ErrReviewBusy = errors.New("an agent review is already running")

// ErrReviewStopped signals that the active review run was interrupted by the
// user (Stop analysis). The scheduler records it as stopped and waits for the
// normal interval instead of retrying immediately.
var ErrReviewStopped = errors.New("agent review stopped")

// ReviewSettings configures the periodic agent review scheduler.
type ReviewSettings struct {
	Enabled         bool `json:"enabled"`
	IntervalSeconds int  `json:"intervalSeconds"`
	MaxPerDay       int  `json:"maxPerDay"`
}

func defaultReviewSettings() ReviewSettings {
	return ReviewSettings{Enabled: true, IntervalSeconds: int(DefaultReviewInterval / time.Second), MaxPerDay: DefaultReviewMaxDay}
}

func normalizeReviewSettings(in ReviewSettings) ReviewSettings {
	out := in
	if out.IntervalSeconds <= 0 {
		out.IntervalSeconds = int(DefaultReviewInterval / time.Second)
	}
	minSec := int(MinReviewInterval / time.Second)
	maxSec := int(MaxReviewInterval / time.Second)
	if out.IntervalSeconds < minSec {
		out.IntervalSeconds = minSec
	}
	if out.IntervalSeconds > maxSec {
		out.IntervalSeconds = maxSec
	}
	if out.MaxPerDay <= 0 {
		out.MaxPerDay = DefaultReviewMaxDay
	}
	if out.MaxPerDay > 10000 {
		out.MaxPerDay = 10000
	}
	return out
}

func (s ReviewSettings) interval() time.Duration {
	return time.Duration(s.IntervalSeconds) * time.Second
}

// ReviewState is the persisted scheduler state.
type ReviewState struct {
	NextReviewAt   time.Time      `json:"nextReviewAt,omitempty"`
	LastReviewAt   time.Time      `json:"lastReviewAt,omitempty"`
	LastFinishedAt time.Time      `json:"lastFinishedAt,omitempty"`
	LastTrigger    string         `json:"lastTrigger,omitempty"`
	LastStatus     string         `json:"lastStatus,omitempty"`
	LastError      string         `json:"lastError,omitempty"`
	LastResponse   string         `json:"lastResponse,omitempty"`
	LastModel      string         `json:"lastModel,omitempty"`
	ActiveRun      *ReviewRunInfo `json:"activeRun,omitempty"`
	Day            string         `json:"day,omitempty"`
	CountToday     int            `json:"countToday"`
	PendingReady   []string       `json:"pendingReady,omitempty"`
}

// ReviewRecord is one agent review attempt (scheduled, event-triggered or manual).
type ReviewRecord struct {
	ID         string    `json:"id"`
	Trigger    string    `json:"trigger"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	Response   string    `json:"response,omitempty"`
	DurationMS int64     `json:"durationMs,omitempty"`
	RunID      string    `json:"runId,omitempty"`
	SessionID  string    `json:"sessionId,omitempty"`
	Model      string    `json:"model,omitempty"`
	ModelID    string    `json:"modelId,omitempty"`
	ProviderID string    `json:"providerId,omitempty"`
	Variant    string    `json:"variant,omitempty"`
	PlanIDs    []string  `json:"planIds,omitempty"`
}

// ReviewSnapshot is the persisted scheduler payload (stored in SQLite settings).
type ReviewSnapshot struct {
	Settings ReviewSettings `json:"settings"`
	State    ReviewState    `json:"state"`
	History  []ReviewRecord `json:"history,omitempty"`
}

// ReviewStatus is the API/UI view of the scheduler.
type ReviewStatus struct {
	Running         bool           `json:"running"`
	Settings        ReviewSettings `json:"settings"`
	IntervalSeconds int            `json:"intervalSeconds"`
	MaxPerDay       int            `json:"maxPerDay"`
	NextReviewAt    time.Time      `json:"nextReviewAt,omitempty"`
	LastReviewAt    time.Time      `json:"lastReviewAt,omitempty"`
	LastFinishedAt  time.Time      `json:"lastFinishedAt,omitempty"`
	LastTrigger     string         `json:"lastTrigger,omitempty"`
	LastStatus      string         `json:"lastStatus,omitempty"`
	LastError       string         `json:"lastError,omitempty"`
	LastResponse    string         `json:"lastResponse,omitempty"`
	LastModel       string         `json:"lastModel,omitempty"`
	ActiveRun       *ReviewRunInfo `json:"activeRun,omitempty"`
	CountToday      int            `json:"countToday"`
	PendingReady    []string       `json:"pendingReady,omitempty"`
	History         []ReviewRecord `json:"history"`
	Plans           []string       `json:"plans,omitempty"`
	Context         string         `json:"context,omitempty"`
}

// ReviewRunInfo describes the chat run started for a review (captured when the
// chat service begins the prompt, including its pinned model/session).
type ReviewRunInfo struct {
	RunID      string    `json:"runId,omitempty"`
	Model      string    `json:"model,omitempty"`
	ModelID    string    `json:"modelId,omitempty"`
	ProviderID string    `json:"providerId,omitempty"`
	Variant    string    `json:"variant,omitempty"`
	SessionID  string    `json:"sessionId,omitempty"`
	StartedAt  time.Time `json:"startedAt,omitempty"`
}

// ReviewRequest is passed to the prompt executor so it can run the review in
// the shared chat session with source/trigger metadata.
type ReviewRequest struct {
	Source  string
	Trigger string
	Prompt  string
	PlanIDs []string
	OnStart func(ReviewRunInfo)
}

// ReviewResponse returns the assistant text and the run metadata captured for
// this review.
type ReviewResponse struct {
	Text       string `json:"text,omitempty"`
	Model      string `json:"model,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	Variant    string `json:"variant,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	RunID      string `json:"runId,omitempty"`
	Stopped    bool   `json:"stopped,omitempty"`
}

// ReviewPromptFunc executes a review prompt in the shared chat/agent session.
// It must call req.OnStart when the underlying run starts.
type ReviewPromptFunc func(ctx context.Context, req ReviewRequest) (ReviewResponse, error)

// SummaryFunc returns compact watch-plan lines for review prompts/status.
type SummaryFunc func() []string

// ContextFunc returns extra runtime context (mode, halt state, budgets, bots).
type ContextFunc func() string

// Scheduler wakes the agent periodically and when a watch plan becomes ready.
// It never runs more than one review at a time and never blocks the watcher.
type Scheduler struct {
	prompt  ReviewPromptFunc
	summary SummaryFunc
	extra   ContextFunc
	log     *Log

	mu            sync.Mutex
	settings      ReviewSettings
	state         ReviewState
	history       []ReviewRecord
	running       bool
	pendingReady  map[string]bool
	pendingManual bool
	seq           int
	now           func() time.Time
	retryAfter    time.Time
	retryCooldown time.Duration
	eventMinGap   time.Duration
	save          func(ReviewSnapshot) error
	audit         func(actor, action, detail string, ts time.Time)
	events        func(eventType string, data map[string]any)
	alert         func(severity, alertType, message string)
	wake          chan struct{}
}

// NewScheduler creates a review scheduler with default settings (enabled,
// every 15 minutes, max 96 reviews/day).
func NewScheduler(prompt ReviewPromptFunc, summary SummaryFunc) *Scheduler {
	return &Scheduler{
		prompt:        prompt,
		summary:       summary,
		settings:      defaultReviewSettings(),
		pendingReady:  map[string]bool{},
		now:           time.Now,
		retryCooldown: DefaultRetryCooldown,
		eventMinGap:   DefaultEventMinGap,
		wake:          make(chan struct{}, 1),
	}
}

// SetSinks attaches audit/event/alert sinks.
func (s *Scheduler) SetSinks(audit func(string, string, string, time.Time), events func(string, map[string]any), alert func(string, string, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit, s.events, s.alert = audit, events, alert
}

// SetSaver persists scheduler settings/state/history. The callback is invoked
// without the scheduler lock; failures are logged via events only.
func (s *Scheduler) SetSaver(save func(ReviewSnapshot) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.save = save
}

// SetContext attaches extra runtime context included in review prompts.
func (s *Scheduler) SetContext(fn ContextFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra = fn
}

// SetLog attaches the shared structured watcher/scheduler log.
func (s *Scheduler) SetLog(l *Log) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = l
}

// SetNow overrides the clock (tests).
func (s *Scheduler) SetNow(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now != nil {
		s.now = now
	}
}

// SetRetryCooldown overrides the delay after a failed/busy review (tests).
func (s *Scheduler) SetRetryCooldown(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 {
		s.retryCooldown = d
	}
}

// SetEventMinGap overrides the minimum gap between event-triggered reviews (tests).
func (s *Scheduler) SetEventMinGap(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d >= 0 {
		s.eventMinGap = d
	}
}

// Settings returns the normalized scheduler settings.
func (s *Scheduler) Settings() ReviewSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// SetSettings validates, stores and persists scheduler settings.
func (s *Scheduler) SetSettings(in ReviewSettings) ReviewSettings {
	normalized := normalizeReviewSettings(in)
	s.mu.Lock()
	s.settings = normalized
	s.retryAfter = time.Time{}
	now := s.now().UTC()
	s.state.NextReviewAt = now.Add(normalized.interval())
	snap := s.snapshotLocked()
	log := s.log
	s.mu.Unlock()
	s.persist(snap)
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: "scheduler", Event: "review.settings", Detail: fmt.Sprintf("enabled=%t interval=%ds maxPerDay=%d", normalized.Enabled, normalized.IntervalSeconds, normalized.MaxPerDay), Data: map[string]any{
			"enabled": normalized.Enabled, "intervalSeconds": normalized.IntervalSeconds, "maxPerDay": normalized.MaxPerDay,
		}})
	}
	return normalized
}

func cloneRunInfo(in *ReviewRunInfo) *ReviewRunInfo {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func (s *Scheduler) snapshotLocked() ReviewSnapshot {
	hist := append([]ReviewRecord(nil), s.history...)
	state := s.state
	state.PendingReady = s.pendingListLocked()
	state.ActiveRun = cloneRunInfo(s.state.ActiveRun)
	return ReviewSnapshot{Settings: s.settings, State: state, History: hist}
}

// Snapshot returns a copy of the persisted scheduler payload.
func (s *Scheduler) Snapshot() ReviewSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Scheduler) persist(snap ReviewSnapshot) {
	s.mu.Lock()
	save := s.save
	s.mu.Unlock()
	if save == nil {
		return
	}
	if err := save(snap); err != nil {
		s.mu.Lock()
		events := s.events
		s.mu.Unlock()
		if events != nil {
			events("agent.review.persist_error", map[string]any{"error": err.Error()})
		}
	}
}

// LoadJSON restores persisted scheduler state. Missing fields keep defaults.
func (s *Scheduler) LoadJSON(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	snap := ReviewSnapshot{Settings: defaultReviewSettings()}
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return err
	}
	snap.Settings = normalizeReviewSettings(snap.Settings)
	if len(snap.History) > maxReviewHistory {
		snap.History = snap.History[len(snap.History)-maxReviewHistory:]
	}
	if snap.State.ActiveRun != nil {
		snap.State.ActiveRun = nil
		if snap.State.LastStatus == "running" {
			snap.State.LastStatus = "stopped"
			snap.State.LastError = "interrupted by daemon restart"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = snap.Settings
	s.state = snap.State
	s.history = append([]ReviewRecord(nil), snap.History...)
	s.pendingReady = map[string]bool{}
	for _, id := range snap.State.PendingReady {
		if id != "" {
			s.pendingReady[id] = true
		}
	}
	if s.settings.Enabled && s.state.NextReviewAt.IsZero() {
		s.state.NextReviewAt = s.now().UTC().Add(s.settings.interval())
	}
	return nil
}

func (s *Scheduler) pendingListLocked() []string {
	if len(s.pendingReady) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.pendingReady))
	for id := range s.pendingReady {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (s *Scheduler) ensureNextLocked(now time.Time) {
	if s.state.NextReviewAt.IsZero() {
		s.state.NextReviewAt = now.Add(s.settings.interval())
	}
}

// NotifyReady records that a watch plan became ready and wakes the scheduler.
// It never runs the agent inline, so the watcher stays cheap and non-blocking.
func (s *Scheduler) NotifyReady(p Plan) {
	if p.ID == "" {
		return
	}
	s.mu.Lock()
	if s.pendingReady == nil {
		s.pendingReady = map[string]bool{}
	}
	s.pendingReady[p.ID] = true
	s.state.PendingReady = s.pendingListLocked()
	events, log := s.events, s.log
	snap := s.snapshotLocked()
	now := s.now().UTC()
	s.mu.Unlock()
	s.persist(snap)
	if events != nil {
		events("watch.ready_notified", map[string]any{"id": p.ID, "symbol": p.Symbol})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: "scheduler", Event: "review.queued", PlanID: p.ID, Symbol: p.Symbol, Status: StatusReady, Detail: "watch plan ready; queued for next agent review"})
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RequestManual asks the running scheduler loop to perform a manual review on
// its next wake-up.
func (s *Scheduler) RequestManual() {
	s.mu.Lock()
	s.pendingManual = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func truncateText(v string, max int) string {
	if len(v) <= max {
		return v
	}
	return v[:max] + "…"
}

// Status returns a snapshot for the API/UI.
func (s *Scheduler) Status(ctx context.Context) ReviewStatus {
	s.mu.Lock()
	now := s.now().UTC()
	s.ensureNextLocked(now)
	st := s.state
	if st.Day != now.Format("2006-01-02") {
		st.CountToday = 0
	}
	settings := s.settings
	running := s.running
	history := make([]ReviewRecord, 0, len(s.history))
	for i := len(s.history) - 1; i >= 0; i-- {
		history = append(history, s.history[i])
	}
	summaryFn, extraFn := s.summary, s.extra
	s.mu.Unlock()

	var plans []string
	if summaryFn != nil {
		plans = summaryFn()
	}
	extra := ""
	if extraFn != nil {
		extra = extraFn()
	}
	return ReviewStatus{
		Running:         running,
		Settings:        settings,
		IntervalSeconds: settings.IntervalSeconds,
		MaxPerDay:       settings.MaxPerDay,
		NextReviewAt:    st.NextReviewAt,
		LastReviewAt:    st.LastReviewAt,
		LastFinishedAt:  st.LastFinishedAt,
		LastTrigger:     st.LastTrigger,
		LastStatus:      st.LastStatus,
		LastError:       st.LastError,
		LastResponse:    st.LastResponse,
		LastModel:       st.LastModel,
		ActiveRun:       cloneRunInfo(st.ActiveRun),
		CountToday:      st.CountToday,
		PendingReady:    append([]string(nil), st.PendingReady...),
		History:         history,
		Plans:           plans,
		Context:         extra,
	}
}

// BuildReviewPrompt creates the autonomous review prompt. It always requires an
// explicit report_decision (including action="wait") and a concrete watch plan
// when the agent decides to keep waiting.
func (s *Scheduler) BuildReviewPrompt(now time.Time, trigger string, pendingIDs []string) string {
	s.mu.Lock()
	settings := s.settings
	nextAt := s.state.NextReviewAt
	if nextAt.IsZero() {
		nextAt = now.Add(settings.interval())
	}
	count := s.state.CountToday
	summaryFn, extraFn := s.summary, s.extra
	s.mu.Unlock()

	var sb strings.Builder
	fmt.Fprintf(&sb, "[SCHEDULED AGENT REVIEW — autonomous check-in, trigger=%s, time=%s]\n\n", trigger, now.UTC().Format(time.RFC3339))
	sb.WriteString("You are the Gullveig trading assistant. This is a periodic autonomous review, not a user chat message.\n")
	sb.WriteString("Review the market, your running bots and any watch plans, then decide whether to act or keep waiting.\n\n")

	sb.WriteString("Context:\n")
	fmt.Fprintf(&sb, "- Trigger: %s\n", trigger)
	if len(pendingIDs) > 0 {
		fmt.Fprintf(&sb, "- Ready watch plans: %s\n", strings.Join(pendingIDs, ", "))
	} else {
		sb.WriteString("- Ready watch plans: none\n")
	}
	fmt.Fprintf(&sb, "- Review count today: %d/%d; next periodic review about %s\n", count, settings.MaxPerDay, nextAt.UTC().Format(time.RFC3339))
	if extraFn != nil {
		if extra := strings.TrimSpace(extraFn()); extra != "" {
			fmt.Fprintf(&sb, "- Runtime: %s\n", extra)
		}
	}

	sb.WriteString("\nWatch plans:\n")
	var plans []string
	if summaryFn != nil {
		plans = summaryFn()
	}
	if len(plans) == 0 {
		sb.WriteString("- (none)\n")
	} else {
		for _, line := range plans {
			fmt.Fprintf(&sb, "- %s\n", line)
		}
	}

	sb.WriteString("\nRequired procedure:\n")
	sb.WriteString("1. Inspect current state with your tools (get_status, list_bots, list_watch_plans, get_market_forecast, get_market_stats, get_risk_limits; get_budget when planning a start).\n")
	sb.WriteString("2. Waiting is a valid outcome; never force a trade. If conditions are not favorable, keep waiting and make the wait explicit by creating or updating a concrete watch plan (create_watch_plan / update_watch_plan) with symbol, strategy, params, budget, conditions, approval mode, reason and expiry.\n")
	sb.WriteString("3. For each ready watch plan decide explicitly: start it (start_watch_plan, or start_bot if parameters changed), or update/cancel it with a reason. Respect the kill switch/halted state, risk limits, symbol whitelist, and live-mode restrictions; do not start a bot while trading is halted.\n")
	sb.WriteString("4. You MUST end by calling report_decision with an explicit summary, rationale and action. Use action=\"wait\" when you decide not to start anything; otherwise use the action you took (e.g. start_bot / start_watch_plan / update_watch_plan).\n")
	sb.WriteString("5. Finish with a short plain-text message: the decision, the reason, and what is being watched until the next review.\n")
	return sb.String()
}

// Start runs the scheduler loop until ctx is cancelled. It checks frequently
// but only invokes the agent when the interval elapsed or a watch plan became
// ready; reviews are single-flight.
func (s *Scheduler) Start(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	s.mu.Lock()
	s.ensureNextLocked(s.now().UTC())
	s.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Step(ctx)
		case <-s.wake:
			s.Step(ctx)
		}
	}
}

// dueTriggerLocked decides whether a review should run now.
func (s *Scheduler) dueTriggerLocked(now time.Time) (trigger string, bypass bool) {
	if s.running {
		return "", false
	}
	if s.pendingManual {
		return "manual", true
	}
	if !s.settings.Enabled {
		return "", false
	}
	if !now.Before(s.retryAfter) {
		s.ensureNextLocked(now)
		switch {
		case len(s.pendingReady) > 0 && now.Sub(s.state.LastFinishedAt) >= s.eventMinGap:
			return "watch_ready", false
		case !now.Before(s.state.NextReviewAt):
			return "schedule", false
		}
	}
	return "", false
}

// Step evaluates whether a review is due and runs at most one. It returns the
// record and true when a review was attempted. Errors are recorded in the
// ReviewRecord (status="error") and never block the watcher.
func (s *Scheduler) Step(ctx context.Context) (ReviewRecord, bool) {
	s.mu.Lock()
	now := s.now().UTC()
	trigger, bypass := s.dueTriggerLocked(now)
	if trigger == "" {
		s.mu.Unlock()
		return ReviewRecord{}, false
	}
	pending := s.pendingListLocked()
	if trigger == "manual" {
		s.pendingManual = false
	}
	s.mu.Unlock()
	rec, ran, _ := s.run(ctx, trigger, pending, bypass)
	return rec, ran
}

// RunNow runs a manual review immediately (single-flight). It bypasses the
// enabled flag, interval and daily cap because it is an explicit user action.
func (s *Scheduler) RunNow(ctx context.Context) (ReviewRecord, error) {
	s.mu.Lock()
	s.pendingManual = false
	pending := s.pendingListLocked()
	s.mu.Unlock()
	rec, ran, err := s.run(ctx, "manual", pending, true)
	if !ran {
		if err != nil {
			return rec, err
		}
		return rec, ErrReviewBusy
	}
	return rec, err
}

func reviewSourceForTrigger(trigger string) string {
	switch trigger {
	case "schedule":
		return "scheduled_review"
	case "watch_ready":
		return "watch_ready_review"
	case "manual":
		return "manual_review"
	}
	return "scheduled_review"
}

func (s *Scheduler) contextString() string {
	s.mu.Lock()
	extra := s.extra
	s.mu.Unlock()
	if extra == nil {
		return ""
	}
	return extra()
}

func (s *Scheduler) run(ctx context.Context, trigger string, pendingIDs []string, bypass bool) (ReviewRecord, bool, error) {
	s.mu.Lock()
	now := s.now().UTC()
	if s.running {
		s.mu.Unlock()
		return ReviewRecord{}, false, ErrReviewBusy
	}
	day := now.Format("2006-01-02")
	if s.state.Day != day {
		s.state.Day = day
		s.state.CountToday = 0
	}
	if !bypass && s.state.CountToday >= s.settings.MaxPerDay {
		s.state.NextReviewAt = now.Add(s.settings.interval())
		snap := s.snapshotLocked()
		log := s.log
		maxDay := s.settings.MaxPerDay
		countToday := s.state.CountToday
		nextAt := s.state.NextReviewAt
		s.mu.Unlock()
		s.persist(snap)
		if log != nil {
			log.Add(LogEntry{Time: now, Actor: "scheduler", Event: "review.skipped", Level: "warn", Detail: fmt.Sprintf("daily review cap reached (%d/%d); next check %s", countToday, maxDay, nextAt.Format(time.RFC3339))})
		}
		return ReviewRecord{}, false, nil
	}
	s.running = true
	s.seq++
	id := fmt.Sprintf("rv-%d-%d", now.UnixNano(), s.seq)
	s.state.LastReviewAt = now
	s.state.LastTrigger = trigger
	s.state.LastStatus = "running"
	s.state.LastError = ""
	s.state.ActiveRun = &ReviewRunInfo{StartedAt: now}
	s.state.CountToday++
	snapStart := s.snapshotLocked()
	promptFn := s.prompt
	events, alert, log := s.events, s.alert, s.log
	s.mu.Unlock()
	contextText := s.contextString()
	s.persist(snapStart)

	if events != nil {
		events("agent.review_started", map[string]any{"id": id, "trigger": trigger, "pendingReady": pendingIDs})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: "scheduler", Event: "review.started", Status: "running", Detail: fmt.Sprintf("trigger=%s pendingReady=%d", trigger, len(pendingIDs)), Data: map[string]any{
			"reviewId": id, "trigger": trigger, "pendingReady": pendingIDs, "context": contextText,
		}})
	}

	prompt := s.BuildReviewPrompt(now, trigger, pendingIDs)
	start := s.now()
	var response ReviewResponse
	var err error
	if promptFn == nil {
		err = fmt.Errorf("agent prompt is not configured")
	} else {
		req := ReviewRequest{
			Source: reviewSourceForTrigger(trigger), Trigger: trigger, Prompt: prompt, PlanIDs: pendingIDs,
			OnStart: func(info ReviewRunInfo) {
				if info.StartedAt.IsZero() {
					info.StartedAt = start
				}
				startedAt := info.StartedAt
				s.mu.Lock()
				s.state.ActiveRun = cloneRunInfo(&info)
				if info.Model != "" {
					s.state.LastModel = info.Model
				}
				snap := s.snapshotLocked()
				ev := s.events
				s.mu.Unlock()
				s.persist(snap)
				if ev != nil {
					ev("agent.review_run_started", map[string]any{
						"id": id, "trigger": trigger, "runId": info.RunID, "model": info.Model,
						"sessionId": info.SessionID,
					})
				}
				if log != nil {
					log.Add(LogEntry{Time: startedAt, Actor: "agent", Event: "review.run_started", Status: "running", Detail: fmt.Sprintf("model=%s session=%s run=%s", info.Model, info.SessionID, info.RunID), Data: map[string]any{
						"reviewId": id, "trigger": trigger, "runId": info.RunID, "model": info.Model,
						"modelId": info.ModelID, "providerId": info.ProviderID, "sessionId": info.SessionID,
					}})
				}
			},
		}
		response, err = promptFn(ctx, req)
	}
	finished := s.now().UTC()
	stopped := response.Stopped || errors.Is(err, ErrReviewStopped)
	rec := ReviewRecord{
		ID: id, Trigger: trigger, StartedAt: now, FinishedAt: finished,
		DurationMS: finished.Sub(start).Milliseconds(),
		RunID:      response.RunID, SessionID: response.SessionID,
		Model: response.Model, ModelID: response.ModelID, ProviderID: response.ProviderID, Variant: response.Variant,
		PlanIDs: append([]string(nil), pendingIDs...),
	}
	switch {
	case stopped:
		rec.Status = "stopped"
	case err != nil:
		rec.Status = "error"
		rec.Error = err.Error()
	default:
		rec.Status = "done"
		rec.Response = truncateText(response.Text, 4000)
	}

	s.mu.Lock()
	s.running = false
	s.state.LastFinishedAt = finished
	s.state.LastStatus = rec.Status
	s.state.LastError = rec.Error
	s.state.ActiveRun = nil
	if rec.Model != "" {
		s.state.LastModel = rec.Model
	}
	switch rec.Status {
	case "done":
		s.state.LastResponse = truncateText(response.Text, 800)
		for _, pid := range pendingIDs {
			delete(s.pendingReady, pid)
		}
		s.state.PendingReady = s.pendingListLocked()
		s.retryAfter = time.Time{}
		s.state.NextReviewAt = finished.Add(s.settings.interval())
	case "stopped":
		// A user-requested stop clears the reviewed pending plans so they are
		// not immediately retriggered; the next regular review stays on schedule.
		for _, pid := range pendingIDs {
			delete(s.pendingReady, pid)
		}
		s.state.PendingReady = s.pendingListLocked()
		s.retryAfter = time.Time{}
		s.state.NextReviewAt = finished.Add(s.settings.interval())
	default:
		s.retryAfter = finished.Add(s.retryCooldown)
		s.state.NextReviewAt = finished.Add(s.retryCooldown)
	}
	s.history = append(s.history, rec)
	if len(s.history) > maxReviewHistory {
		s.history = s.history[len(s.history)-maxReviewHistory:]
	}
	snap := s.snapshotLocked()
	audit := s.audit
	s.mu.Unlock()
	s.persist(snap)

	detail := fmt.Sprintf("%s trigger=%s status=%s", id, trigger, rec.Status)
	if rec.Model != "" {
		detail += " model=" + rec.Model
	}
	if rec.Error != "" {
		detail += " error=" + truncateText(rec.Error, 200)
	}
	if audit != nil {
		audit("scheduler", "agent.review", detail, finished)
	}
	if events != nil {
		eventType := "agent.review_done"
		switch rec.Status {
		case "stopped":
			eventType = "agent.review_stopped"
		case "error":
			eventType = "agent.review_error"
		}
		events(eventType, map[string]any{
			"id": id, "trigger": trigger, "status": rec.Status, "error": rec.Error,
			"runId": rec.RunID, "model": rec.Model, "sessionId": rec.SessionID,
		})
	}
	if log != nil {
		level := "info"
		if rec.Status == "error" {
			level = "error"
		} else if rec.Status == "stopped" {
			level = "warn"
		}
		log.Add(LogEntry{Time: finished, Actor: "scheduler", Event: "review." + rec.Status, Level: level, Status: rec.Status, Detail: detail, Data: map[string]any{
			"reviewId": id, "trigger": trigger, "runId": rec.RunID, "model": rec.Model,
			"sessionId": rec.SessionID, "planIds": rec.PlanIDs, "durationMs": rec.DurationMS,
			"response": truncateText(rec.Response, 300), "error": rec.Error,
		}})
	}
	if alert != nil && rec.Status == "error" {
		alert("warning", "agent.review_failed", detail)
	}
	if rec.Status == "stopped" {
		err = ErrReviewStopped
	}
	return rec, true, err
}
