package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to the gullveigd HTTP control API.
type Client struct {
	base string
	hc   *http.Client
}

func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 15 * time.Second}}
}

type BotView struct {
	ID          string  `json:"id"`
	Symbol      string  `json:"symbol"`
	Strategy    string  `json:"strategy"`
	BudgetQuote float64 `json:"budgetQuote"`
	BudgetBase  float64 `json:"budgetBase"`
	Running     bool    `json:"running"`
	Ticks       int64   `json:"ticks"`
	LastError   string  `json:"lastError,omitempty"`
}

type Budget struct {
	ReservedQuote  float64 `json:"reservedQuote"`
	ReservedBase   float64 `json:"reservedBase"`
	AvailableQuote float64 `json:"availableQuote"`
	AvailableBase  float64 `json:"availableBase"`
}

type StartBotParams struct {
	Symbol          string         `json:"symbol"`
	Strategy        string         `json:"strategy"`
	Params          map[string]any `json:"params,omitempty"`
	BudgetQuote     float64        `json:"budgetQuote"`
	BudgetBase      float64        `json:"budgetBase"`
	IntervalSeconds float64        `json:"intervalSeconds,omitempty"`
	StartPrice      float64        `json:"startPrice,omitempty"`
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data, nil
}

func apiError(status int, data []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return fmt.Errorf("daemon error (%d): %s", status, e.Error)
	}
	return fmt.Errorf("daemon error (%d): %s", status, strings.TrimSpace(string(data)))
}

func (c *Client) StartBot(ctx context.Context, p StartBotParams) (string, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/bots", p)
	if err != nil {
		return "", err
	}
	if status != http.StatusCreated {
		return "", apiError(status, data)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (c *Client) StopBot(ctx context.Context, id string) error {
	status, data, err := c.do(ctx, http.MethodDelete, "/bots/"+id, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return apiError(status, data)
	}
	return nil
}

func (c *Client) ListBots(ctx context.Context) ([]BotView, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/bots", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out struct {
		Bots []BotView `json:"bots"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out.Bots, nil
}

func (c *Client) GetBot(ctx context.Context, id string) (BotView, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/bots/"+id, nil)
	if err != nil {
		return BotView{}, err
	}
	if status != http.StatusOK {
		return BotView{}, apiError(status, data)
	}
	var out BotView
	if err := json.Unmarshal(data, &out); err != nil {
		return BotView{}, err
	}
	return out, nil
}

func (c *Client) Budget(ctx context.Context) (Budget, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/budget", nil)
	if err != nil {
		return Budget{}, err
	}
	if status != http.StatusOK {
		return Budget{}, apiError(status, data)
	}
	var out Budget
	if err := json.Unmarshal(data, &out); err != nil {
		return Budget{}, err
	}
	return out, nil
}

func (c *Client) EmergencyStop(ctx context.Context) error {
	status, data, err := c.do(ctx, http.MethodPost, "/emergency-stop", map[string]any{})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, data)
	}
	return nil
}

func (c *Client) ReportDecision(ctx context.Context, summary, rationale, action string) error {
	status, data, err := c.do(ctx, http.MethodPost, "/agent/decision", map[string]any{
		"summary": summary, "rationale": rationale, "action": action,
	})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, data)
	}
	return nil
}
