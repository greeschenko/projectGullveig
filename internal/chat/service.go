package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrUnavailable = errors.New("chat is unavailable")
	ErrBusy        = errors.New("a reply is already in progress")
)

// Service is the application boundary for the embedded chat: one persistent
// session per workspace and a single in-flight prompt.
type Service struct {
	backend Backend
	prompt  sync.Mutex
}

// NewService creates a chat service (backend may be nil for disabled chat).
func NewService(backend Backend) *Service { return &Service{backend: backend} }

func (s *Service) Status(ctx context.Context) (*Status, error) {
	if s == nil || s.backend == nil {
		return &Status{Available: false, Reason: "chat backend is not configured"}, nil
	}
	return s.backend.Status(ctx)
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
		out.Messages = msgs
	}
	return out, nil
}

func (s *Service) ComposePrompt(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("message text is required")
	}
	return text, nil
}

// Prompt streams one prompt through the backend behind a single-flight lock.
func (s *Service) Prompt(ctx context.Context, text string, emit func(Event)) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	if !s.prompt.TryLock() {
		return fmt.Errorf("%w", ErrBusy)
	}
	defer s.prompt.Unlock()
	return s.backend.Prompt(ctx, text, emit)
}

func (s *Service) Stop(ctx context.Context) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("%w: backend not configured", ErrUnavailable)
	}
	return s.backend.Interrupt(ctx)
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
