// Package opencode integrates a managed OpenCode CLI server as a chat backend
// for WorkOverlord. It owns a dedicated workspace, generates an MCP-focused
// agent config, starts `opencode serve` on loopback, and proxies the OpenCode
// API/event stream behind the application ChatBackend port.
package opencode

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/chat"
)

const (
	agentID         = "gullveig-trader"
	sessionFileName = ".gullveig-session.json"
)

// Config describes the managed chat workspace.
type Config struct {
	Bin       string // explicit binary path; empty = look up opencode in PATH
	Workspace string // dedicated chat directory
	MCPURL    string // WorkOverlord /mcp URL for the generated config
	MCPToken  string // optional bearer token for the MCP server
	Disabled  bool
}

// Manager implements chat.Backend.
type Manager struct {
	cfg       Config
	bin       string
	workspace string
	reason    string

	startMu   sync.Mutex
	started   bool
	cmd       *exec.Cmd
	exitCh    chan error
	baseURL   string
	password  string
	client    *http.Client
	streaming *http.Client

	sessionMu sync.Mutex
	sessionID string
}

var _ chat.Backend = (*Manager)(nil)

// NewManager resolves the binary and workspace lazily; no process is started
// until the chat is actually used.
func NewManager(cfg Config) *Manager {
	m := &Manager{cfg: cfg}
	if cfg.Disabled {
		m.reason = "chat is disabled"
		return m
	}
	workspace, err := filepath.Abs(cfg.Workspace)
	if err != nil || cfg.Workspace == "" {
		workspace = cfg.Workspace
	}
	if workspace == "" {
		workspace = ".workoverlord-chat"
	}
	m.workspace = workspace
	bin := strings.TrimSpace(cfg.Bin)
	if bin == "" {
		found, err := exec.LookPath("opencode")
		if err != nil {
			m.reason = "opencode CLI not found in PATH"
			return m
		}
		bin = found
	}
	if _, err := os.Stat(bin); err != nil {
		m.reason = "opencode binary not found: " + bin
		return m
	}
	m.bin = bin
	m.client = &http.Client{Timeout: 15 * time.Second}
	m.streaming = &http.Client{Transport: &http.Transport{Proxy: nil}}
	return m
}

// Stop terminates the managed OpenCode server. Safe to call multiple times.
func (m *Manager) Stop() {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if m.cmd == nil || m.cmd.Process == nil {
		m.started = false
		return
	}
	_ = m.cmd.Process.Signal(os.Interrupt)
	select {
	case <-m.exitCh:
	case <-time.After(2 * time.Second):
		_ = m.cmd.Process.Kill()
		<-m.exitCh
	}
	m.cmd = nil
	m.exitCh = nil
	m.started = false
}

func (m *Manager) Status(ctx context.Context) (*chat.Status, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if m.reason != "" {
		return &chat.Status{Available: false, Reason: m.reason}, nil
	}
	if err := m.ensureStartedLocked(ctx); err != nil {
		return &chat.Status{Available: false, Reason: err.Error(), Workspace: m.workspace}, nil
	}
	return &chat.Status{
		Available: true, Workspace: m.workspace, SessionID: m.cachedSessionID(),
	}, nil
}

func (m *Manager) ensureStarted(ctx context.Context) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	return m.ensureStartedLocked(ctx)
}

func (m *Manager) ensureStartedLocked(ctx context.Context) error {
	if m.reason != "" {
		return errors.New(m.reason)
	}
	if m.started {
		if m.exitCh != nil {
			select {
			case <-m.exitCh:
				m.cmd = nil
				m.exitCh = nil
				m.started = false
			default:
				return nil
			}
		} else {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Join(m.workspace, ".opencode"), 0o755); err != nil {
		return fmt.Errorf("chat workspace: %w", err)
	}
	if err := m.writeConfig(); err != nil {
		return fmt.Errorf("chat config: %w", err)
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	password, err := randomHex(24)
	if err != nil {
		return err
	}
	cmd := exec.Command(m.bin, "serve", "--hostname", "127.0.0.1", "--port", strconv.Itoa(port))
	cmd.Dir = m.workspace
	cmd.Env = append(os.Environ(), "OPENCODE_SERVER_PASSWORD="+password)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start opencode: %w", err)
	}
	exitCh := make(chan error, 1)
	go func() { exitCh <- cmd.Wait() }()
	m.cmd = cmd
	m.exitCh = exitCh
	m.baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	m.password = password

	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := m.ping(ctx); err == nil {
			m.started = true
			return nil
		}
		select {
		case err := <-exitCh:
			m.cmd = nil
			m.exitCh = nil
			if err == nil {
				return errors.New("opencode serve exited during startup")
			}
			return fmt.Errorf("opencode serve exited: %v", err)
		case <-ctx.Done():
			m.killLocked()
			return ctx.Err()
		case <-deadline.C:
			m.killLocked()
			return errors.New("opencode serve did not become ready")
		case <-ticker.C:
		}
	}
}

func (m *Manager) killLocked() {
	if m.cmd != nil && m.cmd.Process != nil {
		_ = m.cmd.Process.Kill()
	}
	if m.exitCh != nil {
		select {
		case <-m.exitCh:
		case <-time.After(time.Second):
		}
	}
	m.cmd = nil
	m.exitCh = nil
	m.started = false
}

func (m *Manager) ping(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return m.doJSON(cctx, http.MethodGet, "/api/info", nil, nil, nil)
}

func (m *Manager) writeConfig() error {
	mcpServer := map[string]any{
		"type":  "remote",
		"url":   m.cfg.MCPURL,
		"oauth": false,
	}
	if m.cfg.MCPToken != "" {
		mcpServer["headers"] = map[string]string{"Authorization": "Bearer " + m.cfg.MCPToken}
	}
	permissions := []map[string]string{
		{"action": "*", "resource": "*", "effect": "deny"},
		{"action": "gullveig_*", "resource": "*", "effect": "allow"},
		{"action": "opencode_list_mcp_resources", "resource": "*", "effect": "allow"},
		{"action": "opencode_read_mcp_resource", "resource": "gullveig:*", "effect": "allow"},
		{"action": "read", "resource": "*", "effect": "allow"},
		{"action": "glob", "resource": "*", "effect": "allow"},
		{"action": "grep", "resource": "*", "effect": "allow"},
		{"action": "edit", "resource": "*", "effect": "allow"},
		{"action": "external_directory", "resource": "*", "effect": "deny"},
		{"action": "read", "resource": "*.env*", "effect": "deny"},
		{"action": "subagent", "resource": "*", "effect": "deny"},
		{"action": "skill", "resource": "*", "effect": "deny"},
		{"action": "question", "resource": "*", "effect": "deny"},
	}
	config := map[string]any{
		"$schema":       "https://opencode.ai/config.json",
		"default_agent": agentID,
		"mcp":           map[string]any{"servers": map[string]any{"gullveig": mcpServer}},
		"agents": map[string]any{
			agentID: map[string]any{
				"description": "Gullveig trading assistant",
				"mode":        "primary",
				"system": "You are Gullveig's embedded trading assistant. Manage trading only through the " +
					"gullveig MCP tools (gullveig_*): inspect status, market stats, forecasts, news sentiment, " +
					"budget, risk limits and strategies before acting. Before every mutating action " +
					"(start_bot, stop_bot, update_bot_params, emergency_stop, set_risk_limits) call report_decision " +
					"with a concise summary/rationale/action and pass the returned decision id as decision_id " +
					"to that tool. Prefer testnet/dry-run; never read API keys, secrets, .env files or files " +
					"outside this chat workspace. After each action verify the result and briefly explain what " +
					"changed to the user.",
				"permissions": permissions,
			},
		},
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(m.workspace, ".opencode", "opencode.jsonc")
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// --- HTTP helpers ---------------------------------------------------------

func (m *Manager) doJSON(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if m.baseURL == "" {
		return errors.New("opencode server is not started")
	}
	u := m.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return err
	}
	req.SetBasicAuth("opencode", m.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("opencode %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func locationQuery(workspace string) url.Values {
	return url.Values{"location[directory]": {workspace}}
}

func (m *Manager) cachedSessionID() string {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.sessionID != "" {
		return m.sessionID
	}
	id, _ := m.readSessionFile()
	return id
}

func (m *Manager) readSessionFile() (string, error) {
	data, err := os.ReadFile(filepath.Join(m.workspace, sessionFileName))
	if err != nil {
		return "", err
	}
	var state struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return "", err
	}
	return state.SessionID, nil
}

func (m *Manager) saveSessionFile(id string) error {
	data, _ := json.MarshalIndent(map[string]string{"session_id": id}, "", "  ")
	tmp := filepath.Join(m.workspace, sessionFileName+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.workspace, sessionFileName))
}

type ocLocation struct {
	Directory string `json:"directory"`
}

type ocModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant,omitempty"`
}

type ocSession struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Agent    string      `json:"agent"`
	Model    *ocModelRef `json:"model"`
	Location ocLocation  `json:"location"`
	Time     struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}

func (s *ocSession) toChat() *chat.Session {
	if s == nil {
		return nil
	}
	out := &chat.Session{ID: s.ID, Title: s.Title, Agent: s.Agent}
	if s.Model != nil {
		out.Model = &chat.ModelRef{ID: s.Model.ID, ProviderID: s.Model.ProviderID, Variant: s.Model.Variant}
	}
	return out
}

func (m *Manager) EnsureSession(ctx context.Context) (*chat.Session, error) {
	if err := m.ensureStarted(ctx); err != nil {
		return nil, err
	}
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if id, err := m.readSessionFile(); err == nil && id != "" {
		var resp struct {
			Data ocSession `json:"data"`
		}
		if err := m.doJSON(ctx, http.MethodGet, "/api/session/"+url.PathEscape(id), nil, nil, &resp); err == nil &&
			sameDir(resp.Data.Location.Directory, m.workspace) {
			sess := &resp.Data
			if err := m.ensureAgent(ctx, sess); err != nil {
				return nil, err
			}
			m.sessionID = sess.ID
			return sess.toChat(), nil
		}
	}
	var list struct {
		Data []ocSession `json:"data"`
	}
	q := url.Values{"directory": {m.workspace}, "limit": {"50"}, "order": {"desc"}}
	if err := m.doJSON(ctx, http.MethodGet, "/api/session", q, nil, &list); err != nil {
		return nil, err
	}
	candidates := make([]ocSession, 0, len(list.Data))
	for _, s := range list.Data {
		if sameDir(s.Location.Directory, m.workspace) {
			candidates = append(candidates, s)
		}
	}
	if len(candidates) > 1 {
		sort.SliceStable(candidates, func(i, j int) bool {
			ai := candidates[i].Agent == agentID
			aj := candidates[j].Agent == agentID
			if ai != aj {
				return ai
			}
			return candidates[i].Time.Updated > candidates[j].Time.Updated
		})
	}
	if len(candidates) > 0 {
		sess := candidates[0]
		if err := m.ensureAgent(ctx, &sess); err != nil {
			return nil, err
		}
		m.sessionID = sess.ID
		_ = m.saveSessionFile(sess.ID)
		return sess.toChat(), nil
	}
	var created struct {
		Data ocSession `json:"data"`
	}
	if err := m.doJSON(ctx, http.MethodPost, "/api/session", nil, map[string]any{
		"title":    "Gullveig trading chat",
		"agent":    agentID,
		"location": map[string]string{"directory": m.workspace},
	}, &created); err != nil {
		return nil, err
	}
	m.sessionID = created.Data.ID
	_ = m.saveSessionFile(created.Data.ID)
	return created.Data.toChat(), nil
}

// ResetSession creates a fresh OpenCode session in the workspace and makes it
// the active chat session (old sessions remain available in OpenCode history).
func (m *Manager) ResetSession(ctx context.Context) (*chat.Session, error) {
	if err := m.ensureStarted(ctx); err != nil {
		return nil, err
	}
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	var created struct {
		Data ocSession `json:"data"`
	}
	if err := m.doJSON(ctx, http.MethodPost, "/api/session", nil, map[string]any{
		"title":    "Gullveig trading chat",
		"agent":    agentID,
		"location": map[string]string{"directory": m.workspace},
	}, &created); err != nil {
		return nil, err
	}
	m.sessionID = created.Data.ID
	_ = m.saveSessionFile(created.Data.ID)
	return created.Data.toChat(), nil
}

func (m *Manager) ensureAgent(ctx context.Context, sess *ocSession) error {
	if sess.Agent == agentID {
		return nil
	}
	if err := m.doJSON(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sess.ID)+"/agent", nil,
		map[string]string{"agent": agentID}, nil); err != nil {
		return err
	}
	sess.Agent = agentID
	return nil
}

func sameDir(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 == nil && err2 == nil {
		return filepath.Clean(aa) == filepath.Clean(bb)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

type ocModelInfo struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	ModelID    string `json:"modelID"`
	Name       string `json:"name"`
	Enabled    *bool  `json:"enabled"`
	Variants   []struct {
		ID string `json:"id"`
	} `json:"variants"`
}

func (m *Manager) Models(ctx context.Context) ([]chat.Model, *chat.ModelRef, error) {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	var resp struct {
		Data []ocModelInfo `json:"data"`
	}
	if err := m.doJSON(ctx, http.MethodGet, "/api/model", locationQuery(m.workspace), nil, &resp); err != nil {
		return nil, nil, err
	}
	models := make([]chat.Model, 0, len(resp.Data))
	for _, info := range resp.Data {
		if info.Enabled != nil && !*info.Enabled {
			continue
		}
		variants := make([]string, 0, len(info.Variants))
		for _, v := range info.Variants {
			if v.ID != "" {
				variants = append(variants, v.ID)
			}
		}
		models = append(models, chat.Model{
			ID: info.ID, ProviderID: info.ProviderID, ModelID: info.ModelID, Name: info.Name, Variants: variants,
		})
	}
	if sess.Model != nil {
		return models, sess.Model, nil
	}
	var def struct {
		Data *ocModelInfo `json:"data"`
	}
	if err := m.doJSON(ctx, http.MethodGet, "/api/model/default", locationQuery(m.workspace), nil, &def); err == nil && def.Data != nil {
		return models, &chat.ModelRef{ID: def.Data.ID, ProviderID: def.Data.ProviderID}, nil
	}
	return models, nil, nil
}

func (m *Manager) SetModel(ctx context.Context, ref chat.ModelRef) error {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return err
	}
	model := map[string]any{"id": ref.ID, "providerID": ref.ProviderID}
	if ref.Variant != "" {
		model["variant"] = ref.Variant
	}
	return m.doJSON(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sess.ID)+"/model", nil,
		map[string]any{"model": model}, nil)
}

type ocMessage struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Text    string            `json:"text"`
	Content []json.RawMessage `json:"content"`
	Time    struct {
		Created int64 `json:"created"`
	} `json:"time"`
}

func (m *Manager) Messages(ctx context.Context) ([]chat.Message, error) {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []ocMessage `json:"data"`
	}
	q := url.Values{"limit": {"200"}, "order": {"asc"}}
	if err := m.doJSON(ctx, http.MethodGet, "/api/session/"+url.PathEscape(sess.ID)+"/message", q, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]chat.Message, 0, len(resp.Data))
	for _, msg := range resp.Data {
		switch msg.Type {
		case "user":
			out = append(out, chat.Message{
				ID: msg.ID, Role: "user", Text: msg.Text, CreatedAt: msg.Time.Created,
				Parts: []chat.MessagePart{{Type: "text", Text: msg.Text}},
			})
		case "assistant":
			cm := chat.Message{ID: msg.ID, Role: "assistant", CreatedAt: msg.Time.Created}
			var texts []string
			for _, raw := range msg.Content {
				var part struct {
					Type  string          `json:"type"`
					Text  string          `json:"text"`
					ID    string          `json:"id"`
					Name  string          `json:"name"`
					State json.RawMessage `json:"state"`
				}
				if err := json.Unmarshal(raw, &part); err != nil {
					continue
				}
				switch part.Type {
				case "text":
					if part.Text != "" {
						texts = append(texts, part.Text)
						if n := len(cm.Parts); n > 0 && cm.Parts[n-1].Type == "text" {
							cm.Parts[n-1].Text += part.Text
						} else {
							cm.Parts = append(cm.Parts, chat.MessagePart{Type: "text", Text: part.Text})
						}
					}
				case "tool":
					status := "running"
					var st struct {
						Status string `json:"status"`
					}
					if len(part.State) > 0 && json.Unmarshal(part.State, &st) == nil {
						switch st.Status {
						case "completed":
							status = "done"
						case "error":
							status = "error"
						case "running", "streaming":
							status = "running"
						default:
							if st.Status != "" {
								status = st.Status
							}
						}
					}
					tool := chat.Tool{ID: part.ID, Name: part.Name, Status: status}
					cm.Tools = append(cm.Tools, tool)
					tcopy := tool
					cm.Parts = append(cm.Parts, chat.MessagePart{Type: "tool", Tool: &tcopy})
				}
			}
			cm.Text = strings.Join(texts, "")
			if cm.Text != "" || len(cm.Tools) > 0 {
				out = append(out, cm)
			}
		}
	}
	return out, nil
}

type ocEvent struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func (m *Manager) Prompt(ctx context.Context, text string, emit func(chat.Event)) error {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, m.baseURL+"/api/event", nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("opencode", m.password)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := m.streaming.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("opencode event stream: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	events := make(chan ocEvent, 64)
	streamErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" {
				continue
			}
			var ev ocEvent
			if err := json.Unmarshal([]byte(payload), &ev); err != nil {
				continue
			}
			select {
			case events <- ev:
			case <-streamCtx.Done():
				streamErr <- streamCtx.Err()
				return
			}
		}
		if err := scanner.Err(); err != nil {
			streamErr <- err
			return
		}
		streamErr <- io.EOF
	}()

	// Wait until the event subscription is established before prompting.
	connected := false
	for !connected {
		select {
		case ev := <-events:
			if ev.Type == "server.connected" {
				connected = true
			}
		case err := <-streamErr:
			if err == nil || errors.Is(err, io.EOF) {
				return errors.New("opencode event stream closed before prompt")
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	promptCtx, cancelPrompt := context.WithCancel(ctx)
	defer cancelPrompt()
	promptErr := make(chan error, 1)
	go func() {
		promptErr <- m.doJSON(promptCtx, http.MethodPost, "/api/session/"+url.PathEscape(sess.ID)+"/prompt", nil,
			map[string]string{"text": text}, nil)
	}()

	toolNames := map[string]string{}
	for {
		select {
		case err := <-promptErr:
			if err != nil {
				return err
			}
			// Prompt accepted; the event stream delivers the actual progress.
		case ev := <-events:
			done, err := m.handleEvent(ev, sess.ID, toolNames, emit)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		case err := <-streamErr:
			if errors.Is(err, io.EOF) || err == nil {
				return errors.New("opencode event stream ended unexpectedly")
			}
			return err
		case <-ctx.Done():
			_ = m.doJSON(context.Background(), http.MethodPost, "/api/session/"+url.PathEscape(sess.ID)+"/interrupt", nil, nil, nil)
			return ctx.Err()
		}
	}
}

func (m *Manager) handleEvent(ev ocEvent, sessionID string, toolNames map[string]string, emit func(chat.Event)) (done bool, err error) {
	switch ev.Type {
	case "session.text.delta":
		var data struct {
			SessionID string `json:"sessionID"`
			Delta     string `json:"delta"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID && data.Delta != "" {
			emit(chat.Event{Type: "delta", Text: data.Delta})
		}
	case "session.tool.input.started":
		var data struct {
			SessionID string `json:"sessionID"`
			ID        string `json:"id"`
			Name      string `json:"name"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID && data.ID != "" {
			toolNames[data.ID] = data.Name
			emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: data.ID, Name: data.Name, Status: "running"}})
		}
	case "session.tool.called":
		var data struct {
			SessionID string `json:"sessionID"`
			ID        string `json:"id"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID && data.ID != "" {
			name := toolNames[data.ID]
			if name == "" {
				name = "tool"
			}
			emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: data.ID, Name: name, Status: "running"}})
		}
	case "session.tool.success", "session.tool.failed":
		var data struct {
			SessionID string `json:"sessionID"`
			ID        string `json:"id"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID && data.ID != "" {
			name := toolNames[data.ID]
			if name == "" {
				name = "tool"
			}
			status := "done"
			if ev.Type == "session.tool.failed" {
				status = "error"
			}
			emit(chat.Event{Type: "tool", Tool: &chat.Tool{ID: data.ID, Name: name, Status: status}})
		}
	case "permission.asked":
		var data struct {
			ID        string   `json:"id"`
			SessionID string   `json:"sessionID"`
			Action    string   `json:"action"`
			Message   string   `json:"message"`
			Resources []string `json:"resources"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID && data.ID != "" {
			emit(chat.Event{Type: "permission", Permission: &chat.Permission{
				ID: data.ID, Action: data.Action, Message: data.Message, Resources: data.Resources,
			}})
		}
	case "session.execution.failed":
		var data struct {
			SessionID string `json:"sessionID"`
			Error     any    `json:"error"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID {
			msg := "OpenCode execution failed"
			if m, ok := data.Error.(map[string]any); ok {
				if s, ok := m["message"].(string); ok && s != "" {
					msg = s
				}
			}
			emit(chat.Event{Type: "error", Error: msg})
			return true, nil
		}
	case "session.execution.interrupted":
		var data struct {
			SessionID string `json:"sessionID"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID {
			emit(chat.Event{Type: "error", Error: "Interrupted"})
			return true, nil
		}
	case "session.execution.succeeded", "session.idle":
		var data struct {
			SessionID string `json:"sessionID"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.SessionID == sessionID {
			emit(chat.Event{Type: "done"})
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) Interrupt(ctx context.Context) error {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return err
	}
	return m.doJSON(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sess.ID)+"/interrupt", nil, nil, nil)
}

func (m *Manager) ReplyPermission(ctx context.Context, requestID, decision string) error {
	sess, err := m.EnsureSession(ctx)
	if err != nil {
		return err
	}
	return m.doJSON(ctx, http.MethodPost,
		"/api/session/"+url.PathEscape(sess.ID)+"/permission/"+url.PathEscape(requestID)+"/reply",
		nil, map[string]string{"decision": decision}, nil)
}
