package chat

import (
	"context"
	"errors"
	"strings"
	"sync"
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

func TestRunMetadataModelSessionAndBootstrapAnnotation(t *testing.T) {
	fb := &fakeBackend{
		status:  Status{Available: true, Workspace: ".gullveig-chat", SessionID: "s1"},
		session: &Session{ID: "s1", Agent: "gullveig-trader"},
		models: []Model{
			{ID: "m1", ProviderID: "p1", Name: "Alpha"},
			{ID: "m2", ProviderID: "p2", Name: "Beta"},
		},
		model: &ModelRef{ID: "m1", ProviderID: "p1", Variant: "high"},
		prompt: func(_ context.Context, _ string, emit func(Event)) error {
			emit(Event{Type: "delta", Text: "hello "})
			emit(Event{Type: "delta", Text: "world"})
			emit(Event{Type: "done"})
			return nil
		},
	}
	var saved []Run
	svc := NewService(fb)
	svc.SetRunSaver(func(runs []Run) error { saved = append([]Run(nil), runs...); return nil })

	var events []Event
	var started *Run
	run, err := svc.Run(context.Background(), RunRequest{
		Source: RunSourceWatchReadyReview, Trigger: "watch_ready", PlanIDs: []string{"wp-1"},
		Text:    "review prompt",
		Emit:    func(ev Event) { events = append(events, ev) },
		OnStart: func(r Run) { cp := r; started = &cp },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if run.Status != RunStatusDone || run.Source != RunSourceWatchReadyReview || run.Trigger != "watch_ready" {
		t.Fatalf("run = %+v", run)
	}
	if run.ID == "" {
		t.Fatal("missing run id")
	}
	if run.SessionID != "s1" || run.Model == nil || run.Model.ID != "m1" || run.Model.Variant != "high" || run.ModelName != "Alpha" {
		t.Fatalf("run model/session = %+v", run)
	}
	if run.Text != "hello world" || len(run.PlanIDs) != 1 || run.PlanIDs[0] != "wp-1" {
		t.Fatalf("run text/plans = %+v", run)
	}
	if started == nil || started.ModelName != "Alpha" || started.SessionID != "s1" {
		t.Fatalf("OnStart = %+v", started)
	}
	if len(events) < 4 || events[0].Type != "run_started" || events[0].Run == nil || events[0].Run.ModelName != "Alpha" {
		t.Fatalf("events = %+v", events)
	}
	last := events[len(events)-1]
	if last.Type != "run_finished" || last.Run == nil || last.Run.Status != RunStatusDone {
		t.Fatalf("final event = %+v", last)
	}
	if len(saved) != 1 || saved[0].ID != run.ID || saved[0].ModelName != "Alpha" {
		t.Fatalf("saved runs = %+v", saved)
	}
	if !strings.Contains(run.ModelLabel(), "Alpha") || !strings.Contains(run.ModelLabel(), "p1") {
		t.Fatalf("model label = %q", run.ModelLabel())
	}

	// Bootstrap labels the stored scheduled prompt and following reply with
	// source/model/session metadata instead of a raw user message.
	nowMs := time.Now().UnixMilli()
	fb.messages = []Message{
		{ID: "u1", Role: "user", Text: "[SCHEDULED AGENT REVIEW — autonomous check-in, trigger=watch_ready, time=2026-12-23T10:00:00Z]\nbody", CreatedAt: nowMs},
		{ID: "a1", Role: "assistant", Text: "hello world", CreatedAt: nowMs + 1},
		{ID: "u2", Role: "user", Text: "manual question", CreatedAt: nowMs + 2},
		{ID: "a2", Role: "assistant", Text: "manual answer", CreatedAt: nowMs + 3},
	}
	b, err := svc.Bootstrap(context.Background())
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if len(b.Messages) != 4 {
		t.Fatalf("messages = %+v", b.Messages)
	}
	m0 := b.Messages[0]
	if m0.Source != RunSourceWatchReadyReview || m0.Trigger != "watch_ready" || m0.RunID != run.ID || m0.ModelName != "Alpha" || m0.Model == nil || m0.Model.ID != "m1" || m0.SessionID != "s1" {
		t.Fatalf("scheduled prompt message = %+v", m0)
	}
	if b.Messages[1].ModelName != "Alpha" || b.Messages[1].RunID != run.ID {
		t.Fatalf("scheduled reply annotation = %+v", b.Messages[1])
	}
	if b.Messages[2].Source != "" || b.Messages[3].Model != nil {
		t.Fatalf("manual messages should stay unannotated: %+v %+v", b.Messages[2], b.Messages[3])
	}
	if len(b.Runs) != 1 || b.Runs[0].ID != run.ID {
		t.Fatalf("bootstrap runs = %+v", b.Runs)
	}
}

type blockingChatBackend struct {
	mu        sync.Mutex
	started   chan struct{}
	interrupt chan struct{}
	stopped   bool
}

func (b *blockingChatBackend) Status(context.Context) (*Status, error) {
	return &Status{Available: true, SessionID: "sess-shared"}, nil
}
func (b *blockingChatBackend) EnsureSession(context.Context) (*Session, error) {
	return &Session{ID: "sess-shared"}, nil
}
func (b *blockingChatBackend) Models(context.Context) ([]Model, *ModelRef, error) {
	return []Model{{ID: "m1", ProviderID: "p1", Name: "Model One"}}, &ModelRef{ID: "m1", ProviderID: "p1"}, nil
}
func (b *blockingChatBackend) SetModel(context.Context, ModelRef) error    { return nil }
func (b *blockingChatBackend) Messages(context.Context) ([]Message, error) { return nil, nil }
func (b *blockingChatBackend) Prompt(ctx context.Context, text string, emit func(Event)) error {
	close(b.started)
	select {
	case <-b.interrupt:
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(Event{Type: "error", Error: "Interrupted"})
	return nil
}
func (b *blockingChatBackend) Interrupt(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.stopped {
		b.stopped = true
		close(b.interrupt)
	}
	return nil
}
func (b *blockingChatBackend) ReplyPermission(context.Context, string, string) error { return nil }

func TestRunStopClassificationSingleFlightAndSubscribers(t *testing.T) {
	fb := &blockingChatBackend{started: make(chan struct{}), interrupt: make(chan struct{})}
	svc := NewService(fb)
	eventsCh, unsub := svc.Subscribe()
	defer unsub()

	type result struct {
		run Run
		err error
	}
	done := make(chan result, 1)
	go func() {
		run, err := svc.Run(context.Background(), RunRequest{Source: RunSourceScheduledReview, Trigger: "schedule", Text: "auto review"})
		done <- result{run, err}
	}()
	<-fb.started
	active := svc.ActiveRun()
	if active == nil || active.Source != RunSourceScheduledReview || active.ModelName != "Model One" || active.SessionID != "sess-shared" {
		t.Fatalf("active run = %+v", active)
	}
	if _, err := svc.Run(context.Background(), RunRequest{Source: RunSourceUser, Text: "manual"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent Run err = %v, want ErrBusy", err)
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	res := <-done
	if !errors.Is(res.err, ErrInterrupted) || res.run.Status != RunStatusStopped || res.run.Error != "" {
		t.Fatalf("stopped run = %+v err=%v", res.run, res.err)
	}
	if svc.ActiveRun() != nil {
		t.Fatal("active run should be cleared after stop")
	}
	var sawStarted, sawStopped, sawFinished bool
	for {
		select {
		case ev := <-eventsCh:
			switch ev.Type {
			case "run_started":
				sawStarted = ev.Run != nil && ev.Run.ModelName == "Model One" && ev.Run.SessionID == "sess-shared"
			case "stopped":
				sawStopped = ev.RunID == res.run.ID
			case "run_finished":
				sawFinished = ev.Run != nil && ev.Run.Status == RunStatusStopped && ev.Run.ModelName == "Model One"
			}
		default:
			goto drained
		}
	}
drained:
	if !sawStarted || !sawStopped || !sawFinished {
		t.Fatalf("events missing started/stopped/finished: %v %v %v", sawStarted, sawStopped, sawFinished)
	}
	runs := svc.Runs()
	if len(runs) != 1 || runs[0].Status != RunStatusStopped {
		t.Fatalf("runs history = %+v", runs)
	}
}
