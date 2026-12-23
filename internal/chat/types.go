package chat

import (
	"context"
	"time"
)

// Run sources identify who initiated a chat/agent execution.
const (
	RunSourceUser             = "user"
	RunSourceScheduledReview  = "scheduled_review"
	RunSourceWatchReadyReview = "watch_ready_review"
	RunSourceManualReview     = "manual_review"
)

// IsReviewSource reports whether source is an automatic/scheduled agent review.
func IsReviewSource(source string) bool {
	switch source {
	case RunSourceScheduledReview, RunSourceWatchReadyReview, RunSourceManualReview:
		return true
	}
	return false
}

// Run statuses.
const (
	RunStatusRunning = "running"
	RunStatusDone    = "done"
	RunStatusStopped = "stopped"
	RunStatusError   = "error"
)

// Status is the availability and workspace snapshot of the embedded chat.
type Status struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	ActiveRun *Run   `json:"active_run,omitempty"`
}

// ModelRef identifies one model selection for an OpenCode session.
type ModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"provider_id"`
	Variant    string `json:"variant,omitempty"`
}

// Run is one chat/agent execution in the shared persistent session. It pins
// the session id and model snapshot at start so reviews and replies always
// show which model produced them.
type Run struct {
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	Trigger    string    `json:"trigger,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	Model      *ModelRef `json:"model,omitempty"`
	ModelName  string    `json:"model_name,omitempty"`
	PlanIDs    []string  `json:"plan_ids,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Status     string    `json:"status"`
	Text       string    `json:"text,omitempty"`
	Tools      []Tool    `json:"tools,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// ModelLabel returns a human-readable model identifier for displays.
func (r Run) ModelLabel() string {
	name := r.ModelName
	id, provider, variant := "", "", ""
	if r.Model != nil {
		id, provider, variant = r.Model.ID, r.Model.ProviderID, r.Model.Variant
	}
	if name == "" {
		name = id
	}
	if name == "" {
		return ""
	}
	label := name
	if id != "" && name != id {
		label = name + " (" + id + ")"
	}
	if provider != "" {
		label += " · " + provider
	}
	if variant != "" {
		label += " [" + variant + "]"
	}
	return label
}

// Model is one selectable model from the OpenCode catalog.
type Model struct {
	ID         string   `json:"id"`
	ProviderID string   `json:"provider_id"`
	ModelID    string   `json:"model_id"`
	Name       string   `json:"name"`
	Variants   []string `json:"variants,omitempty"`
}

// Session describes the persistent chat session.
type Session struct {
	ID    string    `json:"id"`
	Title string    `json:"title,omitempty"`
	Agent string    `json:"agent,omitempty"`
	Model *ModelRef `json:"model,omitempty"`
}

// Tool is a tool invocation card in chat.
type Tool struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// MessagePart is one ordered content segment of a chat message: either text
// or a tool invocation, preserving the order in which they occurred.
type MessagePart struct {
	Type string `json:"type"` // text | tool
	Text string `json:"text,omitempty"`
	Tool *Tool  `json:"tool,omitempty"`
}

// Message is a chat history entry. Text and Tools are retained for
// compatibility; Parts preserves the interleaved order. Source/Trigger/Model
// annotate scheduled review prompts and the replies produced by a run.
type Message struct {
	ID        string        `json:"id"`
	Role      string        `json:"role"`
	Text      string        `json:"text"`
	Tools     []Tool        `json:"tools,omitempty"`
	Parts     []MessagePart `json:"parts,omitempty"`
	CreatedAt int64         `json:"created_at,omitempty"`
	Source    string        `json:"source,omitempty"`
	Trigger   string        `json:"trigger,omitempty"`
	RunID     string        `json:"run_id,omitempty"`
	SessionID string        `json:"session_id,omitempty"`
	Model     *ModelRef     `json:"model,omitempty"`
	ModelName string        `json:"model_name,omitempty"`
	Status    string        `json:"status,omitempty"`
}

// Permission is an OpenCode permission request surfaced to the UI.
type Permission struct {
	ID        string   `json:"id"`
	Action    string   `json:"action"`
	Message   string   `json:"message,omitempty"`
	Resources []string `json:"resources,omitempty"`
}

// Event is a normalized chat stream event (run_started|delta|tool|permission|
// stopped|run_finished|done|error).
type Event struct {
	Type       string      `json:"type"`
	Text       string      `json:"text,omitempty"`
	Tool       *Tool       `json:"tool,omitempty"`
	Permission *Permission `json:"permission,omitempty"`
	Error      string      `json:"error,omitempty"`
	RunID      string      `json:"run_id,omitempty"`
	Run        *Run        `json:"run,omitempty"`
}

// Bootstrap is everything the chat panel needs when it opens.
type Bootstrap struct {
	Status   Status    `json:"status"`
	Session  *Session  `json:"session,omitempty"`
	Models   []Model   `json:"models"`
	Model    *ModelRef `json:"model,omitempty"`
	Messages []Message `json:"messages"`
	Runs     []Run     `json:"runs,omitempty"`
}

// SessionResetter is an optional Backend capability: start a fresh session
// (used by the "New chat" button) while keeping old sessions in the workspace.
type SessionResetter interface {
	ResetSession(ctx context.Context) (*Session, error)
}

// Backend is implemented by the OpenCode process/API adapter.
type Backend interface {
	Status(ctx context.Context) (*Status, error)
	EnsureSession(ctx context.Context) (*Session, error)
	Models(ctx context.Context) ([]Model, *ModelRef, error)
	SetModel(ctx context.Context, ref ModelRef) error
	Messages(ctx context.Context) ([]Message, error)
	Prompt(ctx context.Context, text string, emit func(Event)) error
	Interrupt(ctx context.Context) error
	ReplyPermission(ctx context.Context, requestID, decision string) error
}
