package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/utils"
)

// AssetReconcile compares expected/actual balances for one base asset.
type AssetReconcile struct {
	Asset    string  `json:"asset"`
	Expected float64 `json:"expected"`
	Actual   float64 `json:"actual"`
	Drift    float64 `json:"drift"`
	OK       bool    `json:"ok"`
}

// ReconcileStatus is the latest account reconciliation snapshot. BaseExpected/
// BaseActual/BaseDrift retain the primary base asset for compatibility; Assets
// carries per-asset results for multi-pair setups.
type ReconcileStatus struct {
	CheckedAt     time.Time        `json:"checkedAt"`
	QuoteExpected float64          `json:"quoteExpected"`
	QuoteActual   float64          `json:"quoteActual"`
	BaseExpected  float64          `json:"baseExpected"`
	BaseActual    float64          `json:"baseActual"`
	QuoteDrift    float64          `json:"quoteDrift"`
	BaseDrift     float64          `json:"baseDrift"`
	Assets        []AssetReconcile `json:"assets,omitempty"`
	OK            bool             `json:"ok"`
	Error         string           `json:"error,omitempty"`
}

// Alert is an operational notification.
type Alert struct {
	Time     time.Time `json:"time"`
	Severity string    `json:"severity"`
	Type     string    `json:"type"`
	Message  string    `json:"message"`
}

// Alert severity constants.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// Tracker stores the latest reconcile state, recent alerts and forwards alert
// notifications to an optional Notifier. It is safe for concurrent use.
type Tracker struct {
	mu        sync.Mutex
	reconcile ReconcileStatus
	alerts    []Alert
	lastAlert map[string]time.Time
	cooldown  time.Duration
	notifier  *Notifier
	now       func() time.Time
}

// NewTracker creates a tracker with a 5m duplicate-alert cooldown.
func NewTracker() *Tracker {
	return &Tracker{
		alerts:    make([]Alert, 0, 64),
		lastAlert: map[string]time.Time{},
		cooldown:  5 * time.Minute,
		now:       time.Now,
	}
}

// SetNotifier attaches a Notifier for outbound alerts.
func (t *Tracker) SetNotifier(n *Notifier) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.notifier = n
}

// SetCooldown configures duplicate alert suppression (0 disables).
func (t *Tracker) SetCooldown(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cooldown = d
}

// RecordReconcile stores the latest reconciliation snapshot.
func (t *Tracker) RecordReconcile(r ReconcileStatus) {
	if r.CheckedAt.IsZero() {
		r.CheckedAt = t.now().UTC()
	}
	r.QuoteDrift = r.QuoteActual - r.QuoteExpected
	r.BaseDrift = r.BaseActual - r.BaseExpected
	if r.Error == "" {
		ok := abs(r.QuoteDrift) <= 1
		if len(r.Assets) > 0 {
			for i := range r.Assets {
				r.Assets[i].Drift = r.Assets[i].Actual - r.Assets[i].Expected
				r.Assets[i].OK = abs(r.Assets[i].Drift) <= 0.001
				ok = ok && r.Assets[i].OK
			}
		} else {
			ok = ok && abs(r.BaseDrift) <= 0.001
		}
		r.OK = ok
	}
	t.mu.Lock()
	t.reconcile = r
	t.mu.Unlock()
}

// RecordReconcileError stores a failed reconciliation attempt.
func (t *Tracker) RecordReconcileError(err error) {
	t.mu.Lock()
	t.reconcile.CheckedAt = t.now().UTC()
	t.reconcile.OK = false
	t.reconcile.Error = err.Error()
	t.mu.Unlock()
}

// Reconcile returns the latest reconciliation snapshot.
func (t *Tracker) Reconcile() ReconcileStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reconcile
}

// Raise records an alert (subject to per-type cooldown) and dispatches it to
// the configured notifier asynchronously. Returns true when the alert was
// accepted (not suppressed by cooldown).
func (t *Tracker) Raise(a Alert) bool {
	now := t.now().UTC()
	if a.Time.IsZero() {
		a.Time = now
	}
	if a.Severity == "" {
		a.Severity = SeverityWarning
	}
	t.mu.Lock()
	key := a.Type
	if t.cooldown > 0 {
		if last, ok := t.lastAlert[key]; ok && now.Sub(last) < t.cooldown {
			t.mu.Unlock()
			return false
		}
	}
	t.lastAlert[key] = now
	t.alerts = append(t.alerts, a)
	if len(t.alerts) > 200 {
		t.alerts = t.alerts[len(t.alerts)-200:]
	}
	n := t.notifier
	t.mu.Unlock()

	if n != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = n.Send(ctx, a)
		}()
	}
	return true
}

// Alerts returns the most recent alerts, newest first.
func (t *Tracker) Alerts(limit int) []Alert {
	t.mu.Lock()
	defer t.mu.Unlock()
	if limit <= 0 || limit > len(t.alerts) {
		limit = len(t.alerts)
	}
	out := make([]Alert, 0, limit)
	for i := len(t.alerts) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, t.alerts[i])
	}
	return out
}

// ForwardRun is a forward-test summary pushed by an external runner.
type ForwardRun struct {
	Name       string          `json:"name"`
	ReceivedAt time.Time       `json:"receivedAt"`
	UpdatedAt  string          `json:"updatedAt,omitempty"`
	Stale      bool            `json:"stale"`
	Summary    json.RawMessage `json:"summary"`
}

// ForwardRegistry stores the latest pushed forward-run summaries.
type ForwardRegistry struct {
	mu   sync.Mutex
	runs map[string]ForwardRun
	now  func() time.Time
}

// NewForwardRegistry creates an empty registry.
func NewForwardRegistry() *ForwardRegistry {
	return &ForwardRegistry{runs: map[string]ForwardRun{}, now: time.Now}
}

// Put validates and stores a JSON summary under name. It extracts the
// "updatedAt" field when present.
func (r *ForwardRegistry) Put(name string, payload []byte) (ForwardRun, error) {
	if name == "" {
		return ForwardRun{}, fmt.Errorf("run name is required")
	}
	var parsed map[string]any
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return ForwardRun{}, fmt.Errorf("invalid JSON summary: %w", err)
	}
	run := ForwardRun{
		Name: name, ReceivedAt: r.now().UTC(),
		Summary: append(json.RawMessage(nil), payload...),
	}
	if u, ok := parsed["updatedAt"].(string); ok {
		run.UpdatedAt = u
	}
	r.mu.Lock()
	r.runs[name] = run
	r.mu.Unlock()
	return run, nil
}

// Get returns a stored run.
func (r *ForwardRegistry) Get(name string) (ForwardRun, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.runs[name]
	if ok {
		run.Stale = r.now().Sub(run.ReceivedAt) > 3*time.Hour
	}
	return run, ok
}

// All returns all runs sorted by name, with stale flag computed.
func (r *ForwardRegistry) All() []ForwardRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ForwardRun, 0, len(r.runs))
	now := r.now()
	for _, run := range r.runs {
		run.Stale = now.Sub(run.ReceivedAt) > 3*time.Hour
		out = append(out, run)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Name < out[j-1].Name; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// StaleNames returns names of runs whose last push is older than maxAge.
func (r *ForwardRegistry) StaleNames(maxAge time.Duration) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []string
	for name, run := range r.runs {
		if maxAge > 0 && now.Sub(run.ReceivedAt) > maxAge {
			out = append(out, name)
		}
	}
	return out
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// WriteRun atomic helper used by tests/scripts to persist a summary file.
func WriteRun(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return utils.WriteFileAtomic(path, data, 0644)
}
