// Package watch implements persisted market watch plans and the deterministic
// watcher that tracks whether conditions for launching a bot became true.
package watch

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// Snapshot is the causal market view evaluated against watch conditions.
type Snapshot struct {
	Symbol        string  `json:"symbol"`
	Price         float64 `json:"price"`
	ATR           float64 `json:"atr"`
	Volatility    float64 `json:"volatility"`
	TrendPct      float64 `json:"trendPct"`
	RangePct      float64 `json:"rangePct"`
	VolPercentile float64 `json:"volPercentile"`
	Regime        string  `json:"regime"`
}

// SnapshotFunc returns the latest causal snapshot for a symbol.
type SnapshotFunc func(ctx context.Context, symbol string) (Snapshot, error)

// Conditions describes what a watch plan is waiting for. Zero values skip the
// corresponding check; Regime empty means any regime.
type Conditions struct {
	Regime           []string `json:"regime,omitempty"`
	MinATR           float64  `json:"minAtr,omitempty"`
	MaxATR           float64  `json:"maxAtr,omitempty"`
	MinAbsTrendPct   float64  `json:"minAbsTrendPct,omitempty"`
	MaxAbsTrendPct   float64  `json:"maxAbsTrendPct,omitempty"`
	MinVolatility    float64  `json:"minVolatility,omitempty"`
	MaxVolatility    float64  `json:"maxVolatility,omitempty"`
	MinVolPercentile float64  `json:"minVolPercentile,omitempty"`
	MaxVolPercentile float64  `json:"maxVolPercentile,omitempty"`
	MinRangePct      float64  `json:"minRangePct,omitempty"`
	MaxRangePct      float64  `json:"maxRangePct,omitempty"`
	ConfirmChecks    int      `json:"confirmChecks,omitempty"`
}

// Approval modes for a plan that becomes ready.
const (
	ApprovalAgentReview = "agent_review"
	ApprovalNotify      = "notify"
	ApprovalAuto        = "auto"
)

// Plan statuses.
const (
	StatusWatching  = "watching"
	StatusReady     = "ready"
	StatusStarted   = "started"
	StatusExpired   = "expired"
	StatusCancelled = "cancelled"
	StatusBlocked   = "blocked"
	StatusEnded     = "ended"
)

// Plan is a persisted "wait for conditions" intention.
type Plan struct {
	ID            string         `json:"id"`
	Symbol        string         `json:"symbol"`
	Strategy      string         `json:"strategy"`
	Params        map[string]any `json:"params,omitempty"`
	BudgetQuote   float64        `json:"budgetQuote"`
	BudgetBase    float64        `json:"budgetBase"`
	StartPrice    float64        `json:"startPrice,omitempty"`
	AutoBuyBase   bool           `json:"autoBuyBase,omitempty"`
	ApprovalMode  string         `json:"approvalMode"`
	Conditions    Conditions     `json:"conditions"`
	Status        string         `json:"status"`
	Reason        string         `json:"reason,omitempty"`
	CreatedBy     string         `json:"createdBy,omitempty"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
	ExpiresAt     time.Time      `json:"expiresAt"`
	ConfirmCount  int            `json:"confirmCount"`
	Progress      string         `json:"progress,omitempty"`
	LastCheckedAt time.Time      `json:"lastCheckedAt,omitempty"`
	LastSnapshot  *Snapshot      `json:"lastSnapshot,omitempty"`
	ReadyAt       time.Time      `json:"readyAt,omitempty"`
	StartedAt     time.Time      `json:"startedAt,omitempty"`
	BotID         string         `json:"botId,omitempty"`
	RunID         string         `json:"runId,omitempty"`
	Error         string         `json:"error,omitempty"`
	EndedAt       time.Time      `json:"endedAt,omitempty"`
	EndReason     string         `json:"endReason,omitempty"`
	DismissedAt   time.Time      `json:"dismissedAt,omitempty"`
}

// Result reports one plan evaluation.
type Result struct {
	Time     time.Time `json:"time"`
	PlanID   string    `json:"planId"`
	Symbol   string    `json:"symbol"`
	Status   string    `json:"status"`
	Progress string    `json:"progress,omitempty"`
	Matched  bool      `json:"matched"`
}

// StartFunc starts a bot from a plan at the given market price.
type StartFunc func(ctx context.Context, plan Plan, price float64) (botID, runID string, err error)

// Engine owns plans and evaluates them against market snapshots.
type Engine struct {
	snapshot SnapshotFunc
	startFn  StartFunc
	botAlive func(botID string) bool
	log      *Log

	mu         sync.Mutex
	plans      map[string]*Plan
	order      []string
	seq        int
	results    []Result
	liveMode   bool
	onSave     func([]Plan) error
	onReady    func(Plan)
	audit      func(actor, action, detail string, ts time.Time)
	events     func(eventType string, data map[string]any)
	alert      func(severity, alertType, message string)
	now        func() time.Time
	lastLogged map[string]string
}

func NewEngine(snapshot SnapshotFunc) *Engine {
	return &Engine{snapshot: snapshot, plans: map[string]*Plan{}, lastLogged: map[string]string{}, now: time.Now}
}

func (e *Engine) SetSinks(audit func(string, string, string, time.Time), events func(string, map[string]any), alert func(string, string, string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.audit, e.events, e.alert = audit, events, alert
}

func (e *Engine) SetStartFunc(fn StartFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startFn = fn
}

// SetBotAlive attaches a liveness check used to mark started plans whose bot
// was stopped/flattened as ended.
func (e *Engine) SetBotAlive(fn func(botID string) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.botAlive = fn
}

// SetLog attaches the shared structured watcher/scheduler log.
func (e *Engine) SetLog(l *Log) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = l
}

func (e *Engine) SetLiveMode(live bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.liveMode = live
}

func (e *Engine) SetOnReady(fn func(Plan)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onReady = fn
}

func (e *Engine) SetSaver(save func([]Plan) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onSave = save
}

func (e *Engine) SetNow(now func() time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now != nil {
		e.now = now
	}
}

// SetPlans replaces the in-memory plan list (used at startup from persistence).
func (e *Engine) SetPlans(list []Plan) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.plans = map[string]*Plan{}
	e.order = nil
	for i := range list {
		p := list[i]
		if p.ID == "" {
			continue
		}
		if p.Status == "" {
			p.Status = StatusWatching
		}
		if p.ApprovalMode == "" || p.ApprovalMode == ApprovalAuto {
			// Watcher is observer/safety-only now: migrate old auto-start plans
			// to agent_review so they never launch bots deterministically.
			p.ApprovalMode = ApprovalAgentReview
		}
		if p.Conditions.ConfirmChecks <= 0 {
			p.Conditions.ConfirmChecks = 3
		}
		e.plans[p.ID] = &p
		e.order = append(e.order, p.ID)
	}
}

func copyPlan(p Plan) Plan {
	out := p
	if p.Params != nil {
		out.Params = make(map[string]any, len(p.Params))
		for k, v := range p.Params {
			out.Params[k] = v
		}
	}
	if p.Conditions.Regime != nil {
		out.Conditions.Regime = append([]string(nil), p.Conditions.Regime...)
	}
	if p.LastSnapshot != nil {
		s := *p.LastSnapshot
		out.LastSnapshot = &s
	}
	return out
}

func (e *Engine) planListLocked() []Plan {
	out := make([]Plan, 0, len(e.order))
	for _, id := range e.order {
		if p, ok := e.plans[id]; ok {
			out = append(out, copyPlan(*p))
		}
	}
	return out
}

func (e *Engine) persistLocked() {
	if e.onSave != nil {
		list := e.planListLocked()
		// Callback is expected to be a fast SQLite settings write.
		_ = e.onSave(list)
	}
}

// Plans returns all plans sorted by creation time.
func (e *Engine) Plans() []Plan {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.planListLocked()
}

// Plan returns a copy of one plan.
func (e *Engine) Plan(id string) (Plan, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.plans[id]
	if !ok {
		return Plan{}, false
	}
	return copyPlan(*p), true
}

// Results returns recent evaluation results (newest first).
func (e *Engine) Results(limit int) []Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.results)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Result, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, e.results[i])
	}
	return out
}

func normalizeApproval(mode string) (string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ApprovalAgentReview, nil
	}
	switch mode {
	case ApprovalAgentReview, ApprovalNotify:
		return mode, nil
	case ApprovalAuto:
		// Legacy/observed alias: the watcher never auto-starts bots anymore.
		return ApprovalAgentReview, nil
	}
	return "", fmt.Errorf("invalid approvalMode %q (want agent_review or notify)", mode)
}

func (e *Engine) newIDLocked(now time.Time) string {
	e.seq++
	return fmt.Sprintf("wp-%d-%d", now.UnixNano(), e.seq)
}

// CreatePlan validates and stores a new watch plan.
func (e *Engine) CreatePlan(ctx context.Context, p Plan, actor string) (Plan, error) {
	if strings.TrimSpace(p.Symbol) == "" {
		return Plan{}, fmt.Errorf("symbol is required")
	}
	if strings.TrimSpace(p.Strategy) == "" {
		return Plan{}, fmt.Errorf("strategy is required")
	}
	if p.BudgetQuote < 0 || p.BudgetBase < 0 || p.StartPrice < 0 {
		return Plan{}, fmt.Errorf("budgets and startPrice must be non-negative")
	}
	mode, err := normalizeApproval(p.ApprovalMode)
	if err != nil {
		return Plan{}, err
	}
	p.ApprovalMode = mode
	if p.Conditions.ConfirmChecks <= 0 {
		p.Conditions.ConfirmChecks = 3
	}
	// Normalize regime names to lowercase.
	for i := range p.Conditions.Regime {
		p.Conditions.Regime[i] = strings.ToLower(strings.TrimSpace(p.Conditions.Regime[i]))
	}
	if p.Params == nil {
		p.Params = map[string]any{}
	}
	p.Symbol = strings.ToUpper(strings.TrimSpace(p.Symbol))
	now := e.now().UTC()
	p.ID = ""
	p.Status = StatusWatching
	p.ConfirmCount = 0
	p.LastCheckedAt = time.Time{}
	p.LastSnapshot = nil
	p.ReadyAt = time.Time{}
	p.StartedAt = time.Time{}
	p.EndedAt = time.Time{}
	p.DismissedAt = time.Time{}
	p.BotID, p.RunID, p.Error, p.Progress, p.EndReason = "", "", "", "", ""
	p.CreatedAt = now
	p.UpdatedAt = now
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = now.Add(24 * time.Hour)
	}
	if !p.ExpiresAt.After(now) {
		return Plan{}, fmt.Errorf("expiresAt must be in the future")
	}
	if actor == "" {
		actor = p.CreatedBy
	}
	if actor == "" {
		actor = "user"
	}
	p.CreatedBy = actor

	e.mu.Lock()
	for _, existing := range e.plans {
		if !existing.DismissedAt.IsZero() || existing.Symbol != p.Symbol || existing.Strategy != p.Strategy {
			continue
		}
		if existing.Status == StatusWatching || existing.Status == StatusReady || existing.Status == StatusBlocked {
			existingID := existing.ID
			e.mu.Unlock()
			return Plan{}, fmt.Errorf("watch plan %s is already active for %s %s; update it instead of creating a duplicate", existingID, p.Symbol, p.Strategy)
		}
	}
	p.ID = e.newIDLocked(now)
	stored := copyPlan(p)
	e.plans[stored.ID] = &stored
	e.order = append(e.order, stored.ID)
	e.persistLocked()
	audit, events, log := e.audit, e.events, e.log
	e.mu.Unlock()

	detail := fmt.Sprintf("%s %s created %s strategy=%s approval=%s (observer-only; never auto-starts)", p.ID, p.Symbol, actor, p.Strategy, p.ApprovalMode)
	if audit != nil {
		audit(actor, "watch.created", detail, now)
	}
	if events != nil {
		events("watch.created", map[string]any{"id": p.ID, "symbol": p.Symbol, "strategy": p.Strategy, "approvalMode": p.ApprovalMode})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.created", PlanID: p.ID, Symbol: p.Symbol, Status: p.Status, Detail: detail, Data: map[string]any{
			"strategy": p.Strategy, "approvalMode": p.ApprovalMode, "budgetQuote": p.BudgetQuote,
			"budgetBase": p.BudgetBase, "conditions": p.Conditions, "expiresAt": p.ExpiresAt,
		}})
	}
	return copyPlan(stored), nil
}

// PatchPlan contains optional plan updates.
type PatchPlan struct {
	Params       map[string]any `json:"params,omitempty"`
	BudgetQuote  *float64       `json:"budgetQuote,omitempty"`
	BudgetBase   *float64       `json:"budgetBase,omitempty"`
	AutoBuyBase  *bool          `json:"autoBuyBase,omitempty"`
	ApprovalMode *string        `json:"approvalMode,omitempty"`
	Conditions   *Conditions    `json:"conditions,omitempty"`
	Reason       *string        `json:"reason,omitempty"`
	ExpiresAt    *time.Time     `json:"expiresAt,omitempty"`
}

// UpdatePlan applies a partial update to a watching/ready plan.
func (e *Engine) UpdatePlan(ctx context.Context, id string, patch PatchPlan, actor string) (Plan, error) {
	e.mu.Lock()
	p, ok := e.plans[id]
	if !ok {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("unknown watch plan %s", id)
	}
	if !p.DismissedAt.IsZero() {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s is dismissed and cannot be edited", id)
	}
	if p.Status != StatusWatching && p.Status != StatusReady && p.Status != StatusBlocked {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s is %s and cannot be edited", id, p.Status)
	}
	if patch.Params != nil {
		p.Params = make(map[string]any, len(patch.Params))
		for k, v := range patch.Params {
			p.Params[k] = v
		}
	}
	if patch.BudgetQuote != nil {
		if *patch.BudgetQuote < 0 {
			e.mu.Unlock()
			return Plan{}, fmt.Errorf("budgetQuote must be >= 0")
		}
		p.BudgetQuote = *patch.BudgetQuote
	}
	if patch.BudgetBase != nil {
		if *patch.BudgetBase < 0 {
			e.mu.Unlock()
			return Plan{}, fmt.Errorf("budgetBase must be >= 0")
		}
		p.BudgetBase = *patch.BudgetBase
	}
	if patch.AutoBuyBase != nil {
		p.AutoBuyBase = *patch.AutoBuyBase
	}
	if patch.ApprovalMode != nil {
		mode, err := normalizeApproval(*patch.ApprovalMode)
		if err != nil {
			e.mu.Unlock()
			return Plan{}, err
		}
		p.ApprovalMode = mode
	}
	if patch.Conditions != nil {
		c := *patch.Conditions
		if c.ConfirmChecks <= 0 {
			c.ConfirmChecks = p.Conditions.ConfirmChecks
			if c.ConfirmChecks <= 0 {
				c.ConfirmChecks = 3
			}
		}
		for i := range c.Regime {
			c.Regime[i] = strings.ToLower(strings.TrimSpace(c.Regime[i]))
		}
		p.Conditions = c
		p.ConfirmCount = 0
	}
	if patch.Reason != nil {
		p.Reason = *patch.Reason
	}
	if patch.ExpiresAt != nil {
		now := e.now().UTC()
		if !patch.ExpiresAt.After(now) {
			e.mu.Unlock()
			return Plan{}, fmt.Errorf("expiresAt must be in the future")
		}
		p.ExpiresAt = patch.ExpiresAt.UTC()
	}
	now := e.now().UTC()
	if p.Status == StatusReady || p.Status == StatusBlocked {
		p.Status = StatusWatching
		p.ConfirmCount = 0
		p.ReadyAt = time.Time{}
		p.Error = ""
	}
	p.UpdatedAt = now
	out := copyPlan(*p)
	delete(e.lastLogged, id)
	e.persistLocked()
	audit, events, log := e.audit, e.events, e.log
	e.mu.Unlock()
	if actor == "" {
		actor = "user"
	}
	if audit != nil {
		audit(actor, "watch.updated", fmt.Sprintf("%s %s updated", id, out.Symbol), now)
	}
	if events != nil {
		events("watch.updated", map[string]any{"id": id, "symbol": out.Symbol, "status": out.Status})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.updated", PlanID: id, Symbol: out.Symbol, Status: out.Status, Detail: fmt.Sprintf("approval=%s", out.ApprovalMode), Data: map[string]any{"approvalMode": out.ApprovalMode, "conditions": out.Conditions, "expiresAt": out.ExpiresAt}})
	}
	return out, nil
}

// CancelPlan marks a plan cancelled.
func (e *Engine) CancelPlan(ctx context.Context, id, actor, reason string) (Plan, error) {
	e.mu.Lock()
	p, ok := e.plans[id]
	if !ok {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("unknown watch plan %s", id)
	}
	if p.Status == StatusStarted {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s was already started", id)
	}
	now := e.now().UTC()
	p.Status = StatusCancelled
	p.Reason = reason
	p.UpdatedAt = now
	out := copyPlan(*p)
	delete(e.lastLogged, id)
	e.persistLocked()
	audit, events, log := e.audit, e.events, e.log
	e.mu.Unlock()
	if actor == "" {
		actor = "user"
	}
	if audit != nil {
		audit(actor, "watch.cancelled", fmt.Sprintf("%s %s reason=%s", id, out.Symbol, reason), now)
	}
	if events != nil {
		events("watch.cancelled", map[string]any{"id": id, "symbol": out.Symbol, "reason": reason})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.cancelled", PlanID: id, Symbol: out.Symbol, Status: out.Status, Detail: reason})
	}
	return out, nil
}

// DismissPlan closes/archives a plan tile. Active waiting plans are cancelled;
// a started plan whose bot no longer exists becomes ended; a started plan with
// a live bot is only dismissed from the active list (the bot keeps running).
func (e *Engine) DismissPlan(ctx context.Context, id, actor, reason string) (Plan, error) {
	e.mu.Lock()
	p, ok := e.plans[id]
	if !ok {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("unknown watch plan %s", id)
	}
	if !p.DismissedAt.IsZero() {
		out := copyPlan(*p)
		e.mu.Unlock()
		return out, nil
	}
	now := e.now().UTC()
	if p.Status == StatusStarted && e.botAlive != nil && p.BotID != "" && !e.botAlive(p.BotID) {
		p.Status = StatusEnded
		p.EndedAt = now
		p.EndReason = "bot stopped"
		p.Progress = "bot no longer running"
	}
	switch p.Status {
	case StatusWatching, StatusReady, StatusBlocked:
		p.Status = StatusCancelled
		if strings.TrimSpace(reason) != "" {
			p.Reason = reason
		}
	}
	if p.EndedAt.IsZero() && (p.Status == StatusCancelled || p.Status == StatusExpired || p.Status == StatusEnded) {
		p.EndedAt = now
	}
	p.DismissedAt = now
	p.UpdatedAt = now
	out := copyPlan(*p)
	delete(e.lastLogged, id)
	e.persistLocked()
	audit, events, log := e.audit, e.events, e.log
	e.mu.Unlock()
	if actor == "" {
		actor = "user"
	}
	detail := fmt.Sprintf("%s %s dismissed status=%s", id, out.Symbol, out.Status)
	if strings.TrimSpace(reason) != "" {
		detail += " reason=" + strings.TrimSpace(reason)
	}
	if audit != nil {
		audit(actor, "watch.dismissed", detail, now)
	}
	if events != nil {
		events("watch.dismissed", map[string]any{"id": id, "symbol": out.Symbol, "status": out.Status, "reason": reason, "botRunning": out.Status == StatusStarted})
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.dismissed", PlanID: id, Symbol: out.Symbol, Status: out.Status, Detail: detail})
	}
	return out, nil
}

// StartPlan launches a bot from a watch plan and marks it started.
func (e *Engine) StartPlan(ctx context.Context, id, actor string, price float64) (Plan, error) {
	e.mu.Lock()
	p, ok := e.plans[id]
	if !ok {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("unknown watch plan %s", id)
	}
	if !p.DismissedAt.IsZero() {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s is dismissed", id)
	}
	if p.Status == StatusStarted {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s was already started", id)
	}
	if p.Status == StatusCancelled || p.Status == StatusExpired || p.Status == StatusEnded {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s is %s", id, p.Status)
	}
	fn := e.startFn
	if fn == nil {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch start function is not configured")
	}
	plan := copyPlan(*p)
	if price <= 0 {
		price = plan.StartPrice
	}
	if price <= 0 && plan.LastSnapshot != nil {
		price = plan.LastSnapshot.Price
	}
	if price <= 0 {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("no start price available for %s", plan.Symbol)
	}
	e.mu.Unlock()

	botID, runID, err := fn(ctx, plan, price)
	now := e.now().UTC()
	e.mu.Lock()
	cur, ok := e.plans[id]
	if !ok {
		e.mu.Unlock()
		return Plan{}, fmt.Errorf("watch plan %s disappeared", id)
	}
	if err != nil {
		cur.Error = err.Error()
		cur.UpdatedAt = now
		if cur.Status == StatusWatching || cur.Status == StatusReady {
			cur.Status = StatusBlocked
		}
		out := copyPlan(*cur)
		e.persistLocked()
		audit, events, alert, log := e.audit, e.events, e.alert, e.log
		e.mu.Unlock()
		if actor == "" {
			actor = "user"
		}
		if audit != nil {
			audit(actor, "watch.blocked", fmt.Sprintf("%s %s: %s", id, out.Symbol, err), now)
		}
		if events != nil {
			events("watch.blocked", map[string]any{"id": id, "symbol": out.Symbol, "error": err.Error()})
		}
		if alert != nil {
			alert("warning", "watch.start_failed", fmt.Sprintf("%s %s: %s", id, out.Symbol, err))
		}
		if log != nil {
			log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.start_failed", PlanID: id, Symbol: out.Symbol, Status: out.Status, Detail: err.Error()})
		}
		return out, err
	}
	cur.Status = StatusStarted
	cur.BotID, cur.RunID = botID, runID
	cur.StartedAt = now
	cur.UpdatedAt = now
	cur.Error = ""
	out := copyPlan(*cur)
	e.persistLocked()
	audit, events, alert, log := e.audit, e.events, e.alert, e.log
	e.mu.Unlock()
	if actor == "" {
		actor = "user"
	}
	detail := fmt.Sprintf("%s %s started bot=%s run=%s price=%.4f strategy=%s", id, out.Symbol, botID, runID, price, out.Strategy)
	if audit != nil {
		audit(actor, "watch.started", detail, now)
	}
	if events != nil {
		events("watch.started", map[string]any{"id": id, "symbol": out.Symbol, "botId": botID, "runId": runID, "price": price})
	}
	if alert != nil {
		alert("info", "watch.started", detail)
	}
	if log != nil {
		log.Add(LogEntry{Time: now, Actor: actor, Event: "watch.started", PlanID: id, Symbol: out.Symbol, Status: out.Status, Detail: detail, Data: map[string]any{
			"botId": botID, "runId": runID, "price": price, "strategy": out.Strategy, "explicit": true,
		}})
	}
	return out, nil
}

func regimeMatchesPlan(want []string, got string) bool {
	if len(want) == 0 {
		return true
	}
	got = strings.ToLower(got)
	for _, w := range want {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || w == "*" || w == got {
			return true
		}
		if w == "trend" && (got == "trend_up" || got == "trend_down") {
			return true
		}
	}
	return false
}

// EvaluateConditions checks a snapshot against conditions and returns matched
// plus a human-readable progress/reason string.
func EvaluateConditions(c Conditions, s Snapshot) (bool, string) {
	var fails []string
	if !regimeMatchesPlan(c.Regime, s.Regime) {
		fails = append(fails, fmt.Sprintf("regime=%s (need %s)", s.Regime, strings.Join(c.Regime, "/")))
	}
	if c.MinATR > 0 && s.ATR < c.MinATR {
		fails = append(fails, fmt.Sprintf("ATR=%.4f < min %.4f", s.ATR, c.MinATR))
	}
	if c.MaxATR > 0 && s.ATR > c.MaxATR {
		fails = append(fails, fmt.Sprintf("ATR=%.4f > max %.4f", s.ATR, c.MaxATR))
	}
	if c.MinAbsTrendPct > 0 && math.Abs(s.TrendPct) < c.MinAbsTrendPct {
		fails = append(fails, fmt.Sprintf("|trend|=%.2f%% < min %.2f%%", math.Abs(s.TrendPct), c.MinAbsTrendPct))
	}
	if c.MaxAbsTrendPct > 0 && math.Abs(s.TrendPct) > c.MaxAbsTrendPct {
		fails = append(fails, fmt.Sprintf("|trend|=%.2f%% > max %.2f%%", math.Abs(s.TrendPct), c.MaxAbsTrendPct))
	}
	if c.MinVolatility > 0 && s.Volatility < c.MinVolatility {
		fails = append(fails, fmt.Sprintf("vol=%.4f < min %.4f", s.Volatility, c.MinVolatility))
	}
	if c.MaxVolatility > 0 && s.Volatility > c.MaxVolatility {
		fails = append(fails, fmt.Sprintf("vol=%.4f > max %.4f", s.Volatility, c.MaxVolatility))
	}
	if c.MinVolPercentile > 0 && s.VolPercentile < c.MinVolPercentile {
		fails = append(fails, fmt.Sprintf("volPctl=%.0f%% < min %.0f%%", s.VolPercentile*100, c.MinVolPercentile*100))
	}
	if c.MaxVolPercentile > 0 && s.VolPercentile > c.MaxVolPercentile {
		fails = append(fails, fmt.Sprintf("volPctl=%.0f%% > max %.0f%%", s.VolPercentile*100, c.MaxVolPercentile*100))
	}
	if c.MinRangePct > 0 && s.RangePct < c.MinRangePct {
		fails = append(fails, fmt.Sprintf("range=%.2f%% < min %.2f%%", s.RangePct, c.MinRangePct))
	}
	if c.MaxRangePct > 0 && s.RangePct > c.MaxRangePct {
		fails = append(fails, fmt.Sprintf("range=%.2f%% > max %.2f%%", s.RangePct, c.MaxRangePct))
	}
	if len(fails) == 0 {
		return true, fmt.Sprintf("conditions met (regime=%s atr=%.4f trend=%.2f%% vol=%.4f)", s.Regime, s.ATR, s.TrendPct, s.Volatility)
	}
	return false, strings.Join(fails, "; ")
}

// Evaluate runs one watcher pass. The watcher is observation/safety-only: it
// reconciles started bots, evaluates conditions, expires plans and emits ready
// events, but never starts bots itself (only explicit StartPlan does that).
func (e *Engine) Evaluate(ctx context.Context) []Result {
	e.mu.Lock()
	ids := append([]string(nil), e.order...)
	now := e.now().UTC()
	snapshotFn := e.snapshot
	botAlive := e.botAlive
	log := e.log
	e.mu.Unlock()

	var out []Result
	var ready []Plan
	snapshots := map[string]Snapshot{}
	snapErr := map[string]error{}
	for _, id := range ids {
		e.mu.Lock()
		p, ok := e.plans[id]
		if !ok {
			e.mu.Unlock()
			continue
		}
		plan := copyPlan(*p)
		status := p.Status
		e.mu.Unlock()

		if status == StatusStarted {
			if botAlive != nil && plan.BotID != "" && !botAlive(plan.BotID) {
				var ended Plan
				didEnd := false
				e.mu.Lock()
				if cur, ok := e.plans[id]; ok && cur.Status == StatusStarted {
					cur.Status = StatusEnded
					cur.EndedAt = now
					cur.EndReason = "bot stopped"
					cur.Progress = "bot no longer running"
					cur.UpdatedAt = now
					ended = copyPlan(*cur)
					e.persistLocked()
					didEnd = true
				}
				audit, events := e.audit, e.events
				e.mu.Unlock()
				if didEnd {
					if audit != nil {
						audit("watcher", "watch.ended", fmt.Sprintf("%s %s bot=%s ended: %s", ended.ID, ended.Symbol, ended.BotID, ended.EndReason), now)
					}
					if events != nil {
						events("watch.ended", map[string]any{"id": ended.ID, "symbol": ended.Symbol, "botId": ended.BotID, "reason": ended.EndReason})
					}
					if log != nil {
						log.Add(LogEntry{Time: now, Actor: "watcher", Event: "watch.ended", PlanID: ended.ID, Symbol: ended.Symbol, Status: ended.Status, Detail: fmt.Sprintf("started bot %s is no longer running; plan marked ended", ended.BotID)})
					}
				}
			}
			continue
		}
		if status != StatusWatching {
			continue
		}
		if !plan.ExpiresAt.IsZero() && now.After(plan.ExpiresAt) {
			e.mu.Lock()
			if cur, ok := e.plans[id]; ok && cur.Status == StatusWatching {
				cur.Status = StatusExpired
				cur.Progress = "expired"
				cur.EndedAt = now
				cur.UpdatedAt = now
				expired := copyPlan(*cur)
				delete(e.lastLogged, id)
				e.persistLocked()
				audit, events := e.audit, e.events
				e.mu.Unlock()
				if audit != nil {
					audit("watcher", "watch.expired", fmt.Sprintf("%s %s expired", expired.ID, expired.Symbol), now)
				}
				if events != nil {
					events("watch.expired", map[string]any{"id": expired.ID, "symbol": expired.Symbol})
				}
				if log != nil {
					log.Add(LogEntry{Time: now, Actor: "watcher", Event: "watch.expired", PlanID: expired.ID, Symbol: expired.Symbol, Status: expired.Status, Detail: "plan expired without meeting conditions"})
				}
			} else {
				e.mu.Unlock()
			}
			continue
		}

		snap, cached := snapshots[plan.Symbol]
		err := snapErr[plan.Symbol]
		if !cached {
			if snapshotFn == nil {
				err = fmt.Errorf("snapshot source not configured")
			} else {
				snap, err = snapshotFn(ctx, plan.Symbol)
			}
			snapshots[plan.Symbol] = snap
			snapErr[plan.Symbol] = err
		}
		if err != nil {
			var logErr string
			e.mu.Lock()
			if cur, ok := e.plans[id]; ok && cur.Status == StatusWatching {
				cur.Error = err.Error()
				cur.UpdatedAt = now
				cur.Progress = "snapshot unavailable: " + err.Error()
				prev := e.lastLogged[id]
				if prev != err.Error() {
					e.lastLogged[id] = err.Error()
					logErr = err.Error()
				}
			}
			e.mu.Unlock()
			if logErr != "" && log != nil {
				log.Add(LogEntry{Time: now, Actor: "watcher", Event: "watch.error", Level: "error", PlanID: id, Symbol: plan.Symbol, Status: StatusWatching, Detail: "snapshot unavailable: " + logErr})
			}
			continue
		}

		matched, progress := EvaluateConditions(plan.Conditions, snap)
		e.mu.Lock()
		cur, ok := e.plans[id]
		if !ok || cur.Status != StatusWatching {
			e.mu.Unlock()
			continue
		}
		prevProgress := cur.Progress
		cur.LastCheckedAt = now
		cur.LastSnapshot = &snap
		cur.UpdatedAt = now
		cur.Error = ""
		if matched {
			cur.ConfirmCount++
		} else {
			cur.ConfirmCount = 0
		}
		need := cur.Conditions.ConfirmChecks
		if need <= 0 {
			need = 1
		}
		cur.Progress = fmt.Sprintf("%s · confirm %d/%d", progress, cur.ConfirmCount, need)
		statusChanged := false
		if cur.ConfirmCount >= need {
			cur.Status = StatusReady
			cur.ReadyAt = now
			cur.Progress = fmt.Sprintf("READY: %s", progress)
			statusChanged = true
		}
		result := Result{Time: now, PlanID: cur.ID, Symbol: cur.Symbol, Status: cur.Status, Progress: cur.Progress, Matched: matched}
		out = append(out, result)
		e.results = append(e.results, result)
		if len(e.results) > 200 {
			e.results = e.results[len(e.results)-200:]
		}
		if statusChanged {
			readyCopy := copyPlan(*cur)
			ready = append(ready, readyCopy)
			delete(e.lastLogged, id)
			e.persistLocked()
			audit, events := e.audit, e.events
			e.mu.Unlock()
			if audit != nil {
				audit("watcher", "watch.ready", fmt.Sprintf("%s %s %s", readyCopy.ID, readyCopy.Symbol, readyCopy.Progress), now)
			}
			if events != nil {
				events("watch.ready", map[string]any{"id": readyCopy.ID, "symbol": readyCopy.Symbol, "strategy": readyCopy.Strategy, "approvalMode": readyCopy.ApprovalMode})
			}
			if log != nil {
				log.Add(LogEntry{Time: now, Actor: "watcher", Event: "watch.ready", PlanID: readyCopy.ID, Symbol: readyCopy.Symbol, Status: readyCopy.Status, Detail: readyCopy.Progress, Snapshot: &snap, Data: map[string]any{
					"approvalMode": readyCopy.ApprovalMode, "confirmChecks": need, "conditions": readyCopy.Conditions, "observerOnly": true,
				}})
			}
		} else {
			progressChanged := cur.Progress != prevProgress
			if matched || cur.ConfirmCount == 0 {
				e.persistLocked()
			}
			var entry LogEntry
			if progressChanged {
				snapCopy := snap
				entry = LogEntry{
					Time: now, Actor: "watcher", Event: "watch.conditions",
					PlanID: cur.ID, Symbol: cur.Symbol, Status: cur.Status, Detail: cur.Progress, Snapshot: &snapCopy,
					Data: map[string]any{"matched": matched, "confirmCount": cur.ConfirmCount, "confirmChecks": need},
				}
			}
			e.mu.Unlock()
			if progressChanged && log != nil {
				log.Add(entry)
			}
		}
	}

	for _, p := range ready {
		e.mu.Lock()
		onReady := e.onReady
		e.mu.Unlock()
		if onReady != nil {
			onReady(p)
		}
	}
	return out
}

// Start evaluates plans periodically until ctx is cancelled.
func (e *Engine) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.Evaluate(ctx)
		}
	}
}

// SortedStatus returns a compact status summary for prompts/UI.
func (e *Engine) Summary() []string {
	plans := e.Plans()
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].CreatedAt.Before(plans[j].CreatedAt) })
	out := make([]string, 0, len(plans))
	for _, p := range plans {
		if !p.DismissedAt.IsZero() {
			continue
		}
		line := fmt.Sprintf("%s %s %s status=%s approval=%s progress=%s", p.ID, p.Symbol, p.Strategy, p.Status, p.ApprovalMode, p.Progress)
		if p.BotID != "" {
			line += " bot=" + p.BotID
		}
		if p.Error != "" {
			line += " error=" + p.Error
		}
		if p.Reason != "" {
			line += " reason=" + p.Reason
		}
		out = append(out, line)
	}
	return out
}
