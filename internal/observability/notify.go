package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Notifier delivers alerts to a generic webhook and/or Telegram bot.
type Notifier struct {
	WebhookURL     string
	TelegramToken  string
	TelegramChatID string
	Client         *http.Client
}

func (n *Notifier) client() *http.Client {
	if n.Client != nil {
		return n.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Enabled reports whether any delivery channel is configured.
func (n *Notifier) Enabled() bool {
	return n != nil && (n.WebhookURL != "" || (n.TelegramToken != "" && n.TelegramChatID != ""))
}

// Send delivers the alert to every configured channel. It returns the first
// error encountered while still attempting remaining channels.
func (n *Notifier) Send(ctx context.Context, a Alert) error {
	if !n.Enabled() {
		return nil
	}
	var firstErr error
	if n.WebhookURL != "" {
		data, err := json.Marshal(map[string]any{
			"time": a.Time, "severity": a.Severity, "type": a.Type, "message": a.Message,
		})
		if err != nil {
			firstErr = err
		} else if err := n.post(ctx, n.WebhookURL, "application/json", data); err != nil {
			firstErr = err
		}
	}
	if n.TelegramToken != "" && n.TelegramChatID != "" {
		text := fmt.Sprintf("[%s] %s: %s", strings.ToUpper(a.Severity), a.Type, a.Message)
		body, _ := json.Marshal(map[string]any{"chat_id": n.TelegramChatID, "text": text})
		u := "https://api.telegram.org/bot" + url.PathEscape(n.TelegramToken) + "/sendMessage"
		if err := n.post(ctx, u, "application/json", body); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (n *Notifier) post(ctx context.Context, u, contentType string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := n.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notify %s: HTTP %d", u, resp.StatusCode)
	}
	return nil
}
