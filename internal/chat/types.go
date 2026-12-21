package chat

import "context"

// Status is the availability and workspace snapshot of the embedded chat.
type Status struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// ModelRef identifies one model selection for an OpenCode session.
type ModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"provider_id"`
	Variant    string `json:"variant,omitempty"`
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
// compatibility; Parts preserves the interleaved order.
type Message struct {
	ID        string        `json:"id"`
	Role      string        `json:"role"`
	Text      string        `json:"text"`
	Tools     []Tool        `json:"tools,omitempty"`
	Parts     []MessagePart `json:"parts,omitempty"`
	CreatedAt int64         `json:"created_at,omitempty"`
}

// Permission is an OpenCode permission request surfaced to the UI.
type Permission struct {
	ID        string   `json:"id"`
	Action    string   `json:"action"`
	Message   string   `json:"message,omitempty"`
	Resources []string `json:"resources,omitempty"`
}

// Event is a normalized chat stream event (delta|tool|permission|done|error).
type Event struct {
	Type       string      `json:"type"`
	Text       string      `json:"text,omitempty"`
	Tool       *Tool       `json:"tool,omitempty"`
	Permission *Permission `json:"permission,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// Bootstrap is everything the chat panel needs when it opens.
type Bootstrap struct {
	Status   Status    `json:"status"`
	Session  *Session  `json:"session,omitempty"`
	Models   []Model   `json:"models"`
	Model    *ModelRef `json:"model,omitempty"`
	Messages []Message `json:"messages"`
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
