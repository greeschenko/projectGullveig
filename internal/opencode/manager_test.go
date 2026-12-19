package opencode

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"greeschenko/projectGullveig/internal/chat"
)

func TestWriteConfigGeneratesTradingAgentAndMCP(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Manager{
		cfg:       Config{MCPURL: "http://127.0.0.1:18090/mcp", MCPToken: "tok"},
		workspace: dir,
	}
	if err := m.writeConfig(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".opencode", "opencode.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["default_agent"] != "gullveig-trader" {
		t.Fatalf("default_agent = %v", cfg["default_agent"])
	}
	mcp := cfg["mcp"].(map[string]any)["servers"].(map[string]any)["gullveig"].(map[string]any)
	if mcp["url"] != "http://127.0.0.1:18090/mcp" || mcp["type"] != "remote" {
		t.Fatalf("mcp config = %+v", mcp)
	}
	headers, _ := mcp["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer tok" {
		t.Fatalf("mcp headers = %+v", headers)
	}
	agent := cfg["agents"].(map[string]any)["gullveig-trader"].(map[string]any)
	sys, _ := agent["system"].(string)
	if !strings.Contains(sys, "report_decision") || !strings.Contains(sys, "decision_id") {
		t.Fatalf("system prompt missing decision trace instructions: %s", sys)
	}
}

func TestManagerUnavailableWithoutBinary(t *testing.T) {
	m := NewManager(Config{Disabled: true})
	st, err := m.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Available || st.Reason == "" {
		t.Fatalf("expected disabled status, got %+v", st)
	}
	m2 := NewManager(Config{Bin: "/nonexistent/opencode", Workspace: t.TempDir()})
	st2, _ := m2.Status(context.Background())
	if st2.Available {
		t.Fatalf("expected unavailable with bad binary: %+v", st2)
	}
}

func TestEnsureSessionRestoresWorkspaceSessionAndMessages(t *testing.T) {
	dir := t.TempDir()
	now := int64(1700000000)
	var agentPatched bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Basic auth expected.
		u, p, ok := r.BasicAuth()
		if !ok || u != "opencode" || p != "pw" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/session":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{
				"id": "ses_old", "agent": "build", "title": "Old", "location": map[string]string{"directory": dir},
			}, {
				"id": "ses_1", "agent": "gullveig-trader", "title": "Chat", "location": map[string]string{"directory": dir},
				"time": map[string]any{"created": now, "updated": now},
			}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/ses_1":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"id": "ses_1", "agent": "gullveig-trader", "title": "Chat", "location": map[string]string{"directory": dir},
			}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/agent"):
			agentPatched = true
			w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/session/ses_1/message":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"id": "m1", "type": "user", "text": "hello", "time": map[string]any{"created": now}},
				{"id": "m2", "type": "assistant", "content": []map[string]any{
					{"type": "text", "text": "world"},
					{"type": "tool", "id": "t1", "name": "gullveig_get_status", "state": map[string]any{"status": "completed"}},
					{"type": "text", "text": " after"},
					{"type": "tool", "id": "t2", "name": "gullveig_start_bot", "state": map[string]any{"status": "error"}},
				}, "time": map[string]any{"created": now + 1}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	m := &Manager{
		workspace: dir, baseURL: ts.URL, password: "pw",
		client: ts.Client(), streaming: ts.Client(), started: true,
	}
	sess, err := m.EnsureSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sess.ID != "ses_1" || sess.Agent != "gullveig-trader" {
		t.Fatalf("session = %+v", sess)
	}
	if agentPatched {
		t.Fatal("should not patch agent when already gullveig-trader")
	}
	// Session id persisted for restore.
	fileData, err := os.ReadFile(filepath.Join(dir, sessionFileName))
	if err != nil || !strings.Contains(string(fileData), "ses_1") {
		t.Fatalf("session file = %s err=%v", fileData, err)
	}
	msgs, err := m.Messages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Text != "hello" || msgs[1].Text != "world after" || len(msgs[1].Tools) != 2 || msgs[1].Tools[0].Status != "done" {
		t.Fatalf("messages = %+v", msgs)
	}
	parts := msgs[1].Parts
	if len(parts) != 4 || parts[0].Type != "text" || parts[0].Text != "world" ||
		parts[1].Type != "tool" || parts[1].Tool.ID != "t1" || parts[1].Tool.Status != "done" ||
		parts[2].Type != "text" || parts[2].Text != " after" ||
		parts[3].Type != "tool" || parts[3].Tool.ID != "t2" || parts[3].Tool.Status != "error" {
		t.Fatalf("ordered parts = %+v", parts)
	}
	if len(msgs[0].Parts) != 1 || msgs[0].Parts[0].Type != "text" || msgs[0].Parts[0].Text != "hello" {
		t.Fatalf("user parts = %+v", msgs[0].Parts)
	}
}

func TestHandleEventNormalization(t *testing.T) {
	m := &Manager{}
	toolNames := map[string]string{}
	var events []chat.Event
	emit := func(e chat.Event) { events = append(events, e) }
	done, err := m.handleEvent(ocEvent{Type: "session.text.delta", Data: json.RawMessage(`{"sessionID":"ses_1","delta":"hi"}`)}, "ses_1", toolNames, emit)
	if err != nil || done || len(events) != 1 || events[0].Type != "delta" || events[0].Text != "hi" {
		t.Fatalf("delta event: done=%v err=%v events=%+v", done, err, events)
	}
	_, _ = m.handleEvent(ocEvent{Type: "session.tool.input.started", Data: json.RawMessage(`{"sessionID":"ses_1","id":"t1","name":"gullveig_get_status"}`)}, "ses_1", toolNames, emit)
	_, _ = m.handleEvent(ocEvent{Type: "session.tool.success", Data: json.RawMessage(`{"sessionID":"ses_1","id":"t1"}`)}, "ses_1", toolNames, emit)
	_, _ = m.handleEvent(ocEvent{Type: "permission.asked", Data: json.RawMessage(`{"id":"p1","sessionID":"ses_1","action":"read","message":"read file"}`)}, "ses_1", toolNames, emit)
	done, err = m.handleEvent(ocEvent{Type: "session.execution.succeeded", Data: json.RawMessage(`{"sessionID":"ses_1"}`)}, "ses_1", toolNames, emit)
	if err != nil || !done {
		t.Fatalf("execution success: done=%v err=%v", done, err)
	}
	if len(events) != 5 || events[1].Type != "tool" || events[2].Tool.Status != "done" || events[3].Type != "permission" || events[3].Permission.ID != "p1" || events[4].Type != "done" {
		t.Fatalf("events = %+v", events)
	}
	// Events for another session must be ignored.
	done, _ = m.handleEvent(ocEvent{Type: "session.execution.succeeded", Data: json.RawMessage(`{"sessionID":"other"}`)}, "ses_1", toolNames, emit)
	if done {
		t.Fatal("event from other session should be ignored")
	}
}

func TestStatusMissingWorkspace(t *testing.T) {
	// NewManager with explicit missing binary reports unavailable without touching dirs.
	m := NewManager(Config{Bin: filepath.Join(t.TempDir(), "missing"), Workspace: filepath.Join(t.TempDir(), "ws")})
	st, err := m.Status(context.Background())
	if err != nil || st.Available {
		t.Fatalf("status = %+v err=%v", st, err)
	}
	_, _ = io.Discard.Write(nil)
}
