package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/chat"
)

type fakeChatBackend struct {
	status  chat.Status
	prompts []string
	stopped bool
	perm    string
	model   chat.ModelRef
}

func (f *fakeChatBackend) Status(context.Context) (*chat.Status, error) { return &f.status, nil }
func (f *fakeChatBackend) EnsureSession(context.Context) (*chat.Session, error) {
	return &chat.Session{ID: "s1", Agent: "gullveig-trader"}, nil
}
func (f *fakeChatBackend) Models(context.Context) ([]chat.Model, *chat.ModelRef, error) {
	return []chat.Model{{ID: "m1", ProviderID: "p1", Name: "Demo"}}, &chat.ModelRef{ID: "m1", ProviderID: "p1"}, nil
}
func (f *fakeChatBackend) SetModel(_ context.Context, ref chat.ModelRef) error {
	f.model = ref
	return nil
}
func (f *fakeChatBackend) Messages(context.Context) ([]chat.Message, error) {
	t := &chat.Tool{ID: "t1", Name: "gullveig_get_status", Status: "done"}
	return []chat.Message{{ID: "1", Role: "assistant", Text: "hello", Tools: []chat.Tool{*t}, Parts: []chat.MessagePart{{Type: "text", Text: "hello"}, {Type: "tool", Tool: t}}}}, nil
}
func (f *fakeChatBackend) Prompt(_ context.Context, text string, emit func(chat.Event)) error {
	f.prompts = append(f.prompts, text)
	emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: "t1", Name: "gullveig_get_status", Status: "running"}})
	emit(chat.Event{Type: "delta", Text: "Echo: "})
	emit(chat.Event{Type: "delta", Text: text})
	emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: "t1", Name: "gullveig_get_status", Status: "done"}})
	emit(chat.Event{Type: "done"})
	return nil
}
func (f *fakeChatBackend) Interrupt(context.Context) error { f.stopped = true; return nil }
func (f *fakeChatBackend) ReplyPermission(_ context.Context, id, dec string) error {
	f.perm = id + ":" + dec
	return nil
}

func TestChatEndpoints(t *testing.T) {
	mgr := testMgr()
	be := &fakeChatBackend{status: chat.Status{Available: true, Workspace: ".gullveig-chat", SessionID: "s1"}}
	srv := New(mgr, nil)
	srv.SetChat(chat.NewService(be))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, out := doJSON(t, http.MethodGet, ts.URL+"/chat/status", nil)
	if out["available"] != true || out["session_id"] != "s1" {
		t.Fatalf("status = %v", out)
	}
	_, out = doJSON(t, http.MethodGet, ts.URL+"/chat/bootstrap", nil)
	if out["session"] == nil || len(out["messages"].([]any)) != 1 || len(out["models"].([]any)) != 1 {
		t.Fatalf("bootstrap = %v", out)
	}
	msg0 := out["messages"].([]any)[0].(map[string]any)
	if parts, _ := msg0["parts"].([]any); len(parts) != 2 || parts[1].(map[string]any)["type"] != "tool" {
		t.Fatalf("bootstrap message parts = %v", msg0)
	}
	// Empty message rejected before SSE.
	bad, _ := http.Post(ts.URL+"/chat/messages", "application/json", strings.NewReader(`{"text":"   "}`))
	bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty prompt status = %d", bad.StatusCode)
	}

	// Streaming SSE prompt.
	resp, err := http.Post(ts.URL+"/chat/messages", "application/json", strings.NewReader(`{"text":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("messages status=%d ct=%s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var body strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		body.Write(buf[:n])
		if err != nil {
			break
		}
	}
	text := body.String()
	for _, want := range []string{`event: tool`, `"name":"gullveig_get_status"`, `event: delta`, `"text":"ping"`, `event: done`} {
		if !strings.Contains(text, want) {
			t.Errorf("SSE missing %q:\n%s", want, text)
		}
	}
	if len(be.prompts) != 1 || be.prompts[0] != "ping" {
		t.Fatalf("prompts = %v", be.prompts)
	}

	// Stop, model, permission.
	resp2, _ := doJSON(t, http.MethodPost, ts.URL+"/chat/stop", map[string]any{})
	if resp2.StatusCode != http.StatusOK || !be.stopped {
		t.Fatalf("stop failed: %d %v", resp2.StatusCode, be.stopped)
	}
	resp2, out = doJSON(t, http.MethodPost, ts.URL+"/chat/model", map[string]any{"id": "m2", "provider_id": "p2"})
	if resp2.StatusCode != http.StatusOK || be.model.ID != "m2" {
		t.Fatalf("model failed: %d %v %s", resp2.StatusCode, be.model, out)
	}
	resp2, _ = doJSON(t, http.MethodPost, ts.URL+"/chat/permissions/r1", map[string]any{"decision": "once"})
	if resp2.StatusCode != http.StatusOK || be.perm != "r1:once" {
		t.Fatalf("permission failed: %d %s", resp2.StatusCode, be.perm)
	}
	resp2, _ = doJSON(t, http.MethodPost, ts.URL+"/chat/permissions/r1", map[string]any{"decision": "bogus"})
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad permission status = %d", resp2.StatusCode)
	}

	// Unavailable backend -> 503 on messages.
	beAvailableFalse := &fakeChatBackend{status: chat.Status{Available: false, Reason: "opencode CLI not found"}}
	srv2 := New(mgr, nil)
	srv2.SetChat(chat.NewService(beAvailableFalse))
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()
	r3, _ := http.Post(ts2.URL+"/chat/messages", "application/json", strings.NewReader(`{"text":"hi"}`))
	r3.Body.Close()
	if r3.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d", r3.StatusCode)
	}
	// nil chat service
	srv3 := New(mgr, nil)
	ts3 := httptest.NewServer(srv3.Handler())
	defer ts3.Close()
	_, out = doJSON(t, http.MethodGet, ts3.URL+"/chat/status", nil)
	if out["available"] != false {
		t.Fatalf("nil status = %v", out)
	}
	_ = json.Valid
}

type slowChatBackend struct {
	fakeChatBackend
	mu       sync.Mutex
	started  chan struct{}
	release  chan struct{}
	stopped  bool
	stopOnce sync.Once
}

func (b *slowChatBackend) Prompt(_ context.Context, _ string, emit func(chat.Event)) error {
	close(b.started)
	emit(chat.Event{Type: "delta", Text: "working "})
	<-b.release
	b.mu.Lock()
	stopped := b.stopped
	b.mu.Unlock()
	if stopped {
		emit(chat.Event{Type: "error", Error: "Interrupted"})
		return nil
	}
	emit(chat.Event{Type: "delta", Text: "done"})
	emit(chat.Event{Type: "done"})
	return nil
}

func (b *slowChatBackend) Interrupt(context.Context) error {
	b.mu.Lock()
	b.stopped = true
	b.mu.Unlock()
	b.stopOnce.Do(func() { close(b.release) })
	return nil
}

func TestChatLiveEventsRunsAndStopAnalysis(t *testing.T) {
	mgr := testMgr()
	be := &slowChatBackend{
		fakeChatBackend: fakeChatBackend{status: chat.Status{Available: true, Workspace: ".gullveig-chat", SessionID: "s1"}},
		started:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	svc := chat.NewService(be)
	srv := New(mgr, nil)
	srv.SetChat(svc)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/chat/events", nil)
	evResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("chat events connect: %v", err)
	}
	if evResp.StatusCode != http.StatusOK || !strings.HasPrefix(evResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("chat events status=%d ct=%s", evResp.StatusCode, evResp.Header.Get("Content-Type"))
	}
	events := make(chan chat.Event, 32)
	go func() {
		defer evResp.Body.Close()
		sc := bufio.NewScanner(evResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev chat.Event
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) == nil {
				events <- ev
			}
		}
		close(events)
	}()

	msgDone := make(chan error, 1)
	go func() {
		resp, err := http.Post(ts.URL+"/chat/messages", "application/json", strings.NewReader(`{"text":"long analysis"}`))
		if err != nil {
			msgDone <- err
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msgDone <- fmt.Errorf("messages status %d", resp.StatusCode)
			return
		}
		msgDone <- nil
	}()
	select {
	case <-be.started:
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not start")
	}

	// Active run is visible through /chat/runs with pinned model/session.
	_, out := doJSON(t, http.MethodGet, ts.URL+"/chat/runs", nil)
	active, _ := out["active"].(map[string]any)
	if active == nil || active["source"] != chat.RunSourceUser || active["model_name"] != "Demo" || active["session_id"] != "s1" {
		t.Fatalf("active run = %v", active)
	}

	// Stop via the review stop endpoint interrupts the shared active run.
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/agent/review/stop", map[string]any{})
	if resp.StatusCode != http.StatusOK || out["stopped"] != true {
		t.Fatalf("stop analysis = %d %v", resp.StatusCode, out)
	}
	select {
	case err := <-msgDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stopped prompt did not finish")
	}

	var sawStart, sawStopped bool
	deadline := time.After(3 * time.Second)
	for !sawStopped {
		select {
		case ev := <-events:
			switch ev.Type {
			case "run_started":
				if ev.Run != nil && ev.Run.ModelName == "Demo" && ev.Run.SessionID == "s1" && ev.Run.Source == chat.RunSourceUser {
					sawStart = true
				}
			case "run_finished":
				if ev.Run != nil && ev.Run.Status == chat.RunStatusStopped && ev.Run.ModelName == "Demo" {
					sawStopped = true
				}
			}
		case <-deadline:
			t.Fatalf("chat events missing start/finished: start=%v stopped=%v", sawStart, sawStopped)
		}
	}
	if !sawStart {
		t.Fatal("missing run_started metadata event")
	}

	_, out = doJSON(t, http.MethodGet, ts.URL+"/chat/runs", nil)
	if out["active"] != nil {
		t.Fatalf("active run should be cleared: %v", out["active"])
	}
	runs, _ := out["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs = %v", out["runs"])
	}
	first := runs[0].(map[string]any)
	if first["status"] != chat.RunStatusStopped || first["model_name"] != "Demo" || first["session_id"] != "s1" {
		t.Fatalf("history run = %v", first)
	}
}
