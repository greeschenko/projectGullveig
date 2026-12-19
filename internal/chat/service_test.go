package chat

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeBackend struct {
	status   Status
	session  *Session
	models   []Model
	model    *ModelRef
	messages []Message
	prompt   func(ctx context.Context, text string, emit func(Event)) error
	stopped  bool
	perm     string
}

func (f *fakeBackend) Status(context.Context) (*Status, error) { return &f.status, nil }
func (f *fakeBackend) EnsureSession(context.Context) (*Session, error) {
	return f.session, nil
}
func (f *fakeBackend) Models(context.Context) ([]Model, *ModelRef, error) {
	return f.models, f.model, nil
}
func (f *fakeBackend) SetModel(_ context.Context, ref ModelRef) error {
	f.model = &ref
	return nil
}
func (f *fakeBackend) Messages(context.Context) ([]Message, error) { return f.messages, nil }
func (f *fakeBackend) Prompt(ctx context.Context, text string, emit func(Event)) error {
	if f.prompt != nil {
		return f.prompt(ctx, text, emit)
	}
	emit(Event{Type: "delta", Text: "hi"})
	emit(Event{Type: "done"})
	return nil
}
func (f *fakeBackend) Interrupt(context.Context) error { f.stopped = true; return nil }
func (f *fakeBackend) ReplyPermission(_ context.Context, id, dec string) error {
	f.perm = id + ":" + dec
	return nil
}

func TestServiceBootstrapAndPrompt(t *testing.T) {
	now := time.Now()
	fb := &fakeBackend{
		status:   Status{Available: true, Workspace: ".gullveig-chat", SessionID: "s1"},
		session:  &Session{ID: "s1", Agent: "gullveig-trader"},
		models:   []Model{{ID: "m1", ProviderID: "p1", Name: "Model"}},
		model:    &ModelRef{ID: "m1", ProviderID: "p1"},
		messages: []Message{{ID: "1", Role: "user", Text: "old", CreatedAt: now.Unix()}},
	}
	svc := NewService(fb)
	b, err := svc.Bootstrap(context.Background())
	if err != nil || !b.Status.Available || b.Session.ID != "s1" || len(b.Messages) != 1 || len(b.Models) != 1 {
		t.Fatalf("bootstrap = %+v err=%v", b, err)
	}
	if _, err := svc.ComposePrompt("   "); err == nil {
		t.Fatal("empty prompt should fail")
	}
	var events []Event
	if err := svc.Prompt(context.Background(), "hello", func(e Event) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Type != "delta" || events[1].Type != "done" {
		t.Fatalf("events = %+v", events)
	}
	if err := svc.Stop(context.Background()); err != nil || !fb.stopped {
		t.Fatalf("stop failed: %v", err)
	}
	ref, err := svc.SetModel(context.Background(), ModelRef{ID: "m2", ProviderID: "p2"})
	if err != nil || ref.ID != "m2" || fb.model.ID != "m2" {
		t.Fatalf("set model: %v %+v", err, ref)
	}
	if err := svc.ReplyPermission(context.Background(), "r1", "always"); err != nil || fb.perm != "r1:always" {
		t.Fatalf("permission: %v %q", err, fb.perm)
	}
	if err := svc.ReplyPermission(context.Background(), "r1", "bogus"); err == nil {
		t.Fatal("expected invalid decision error")
	}
}

func TestServiceUnavailableAndBusy(t *testing.T) {
	svc := NewService(nil)
	st, err := svc.Status(context.Background())
	if err != nil || st.Available {
		t.Fatalf("nil service status = %+v err=%v", st, err)
	}
	if _, err := svc.Bootstrap(context.Background()); err != nil {
		t.Fatalf("nil bootstrap should not error: %v", err)
	}
	if err := svc.Prompt(context.Background(), "x", func(Event) {}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	fb := &fakeBackend{status: Status{Available: true}, prompt: func(ctx context.Context, text string, emit func(Event)) error {
		close(started)
		<-release
		emit(Event{Type: "done"})
		return nil
	}}
	svc2 := NewService(fb)
	done := make(chan error, 1)
	go func() { done <- svc2.Prompt(context.Background(), "a", func(Event) {}) }()
	<-started
	if err := svc2.Prompt(context.Background(), "b", func(Event) {}); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
