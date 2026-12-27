package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/news"
)

// Client talks to the gullveigd HTTP control API.
type Client struct {
	base  string
	hc    *http.Client
	token string
}

func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), hc: &http.Client{Timeout: 90 * time.Second}}
}

// SetToken configures an optional bearer token sent with every request.
func (c *Client) SetToken(token string) { c.token = token }

type decisionCtxKey struct{}

// WithDecisionID attaches a decision id to the request context; mcpbridge sends
// it as X-Decision-ID so daemon events can be correlated with the decision.
func WithDecisionID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, decisionCtxKey{}, id)
}

// DecisionIDFromContext returns the decision id attached to ctx (0 if none).
func DecisionIDFromContext(ctx context.Context) int64 {
	if v, ok := ctx.Value(decisionCtxKey{}).(int64); ok {
		return v
	}
	return 0
}

// AgentActionInput describes one traced MCP tool invocation.
type AgentActionInput struct {
	Agent      string `json:"agent"`
	Session    string `json:"session"`
	DecisionID int64  `json:"decisionId"`
	Tool       string `json:"tool"`
	Args       string `json:"args"`
	Result     string `json:"result"`
	Error      string `json:"error"`
	DurationMS int64  `json:"durationMs"`
	Mutating   bool   `json:"mutating"`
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
	StatusText  string  `json:"statusText,omitempty"`
	OpenOrders  int     `json:"openOrders"`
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
	AutoBuyBase     bool           `json:"autoBuyBase,omitempty"`
}

// ListTemplates returns saved strategy templates.
func (c *Client) ListTemplates(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/templates")
}

// PutTemplates replaces saved strategy templates.
func (c *Client) PutTemplates(ctx context.Context, templatesJSON string) (map[string]any, error) {
	var body struct {
		Templates json.RawMessage `json:"templates"`
	}
	body.Templates = json.RawMessage(templatesJSON)
	if !json.Valid(body.Templates) {
		return nil, fmt.Errorf("templates_json is not valid JSON")
	}
	status, data, err := c.do(ctx, http.MethodPut, "/templates", body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// ApplyTemplate starts a bot from a saved template.
func (c *Client) ApplyTemplate(ctx context.Context, name, symbol string, budgetQuote, budgetBase, startPrice float64) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/templates/"+url.PathEscape(name)+"/apply", map[string]any{
		"symbol": symbol, "budgetQuote": budgetQuote, "budgetBase": budgetBase, "startPrice": startPrice,
	})
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// DeleteTemplate deletes a saved template.
func (c *Client) DeleteTemplate(ctx context.Context, name string) error {
	status, data, err := c.do(ctx, http.MethodDelete, "/templates/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, data)
	}
	return nil
}

// PortfolioAnalytics returns period portfolio analytics.
func (c *Client) PortfolioAnalytics(ctx context.Context, period, from, to string) (map[string]any, error) {
	q := url.Values{}
	if period != "" {
		q.Set("period", period)
	}
	if from != "" {
		q.Set("from", from)
	}
	if to != "" {
		q.Set("to", to)
	}
	path := "/analytics/portfolio"
	if e := q.Encode(); e != "" {
		path += "?" + e
	}
	return c.getJSON(ctx, path)
}

// AutomationRules returns configured automation rules.
func (c *Client) AutomationRules(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/automation/rules")
}

// SetAutomationRules replaces automation rules with a JSON payload.
func (c *Client) SetAutomationRules(ctx context.Context, rulesJSON string) (map[string]any, error) {
	var body struct {
		Rules json.RawMessage `json:"rules"`
	}
	body.Rules = json.RawMessage(rulesJSON)
	if !json.Valid(body.Rules) {
		return nil, fmt.Errorf("rules_json is not valid JSON")
	}
	status, data, err := c.do(ctx, http.MethodPut, "/automation/rules", body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// EvaluateAutomation runs all automation rules once.
func (c *Client) EvaluateAutomation(ctx context.Context) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/automation/evaluate", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// AutomationResults returns recent automation rule results.
func (c *Client) AutomationResults(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/automation/results")
}

// WatchPlans lists persisted watch plans and recent evaluation results.
func (c *Client) WatchPlans(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/watch-plans")
}

// CreateWatchPlan creates a persisted watch plan.
func (c *Client) CreateWatchPlan(ctx context.Context, body map[string]any) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/watch-plans", body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// UpdateWatchPlan partially updates a watch plan.
func (c *Client) UpdateWatchPlan(ctx context.Context, id string, patch map[string]any) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPatch, "/watch-plans/"+url.PathEscape(id), patch)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// CancelWatchPlan cancels a watch plan.
func (c *Client) CancelWatchPlan(ctx context.Context, id, reason string) (map[string]any, error) {
	body := map[string]any{}
	if reason != "" {
		body["reason"] = reason
	}
	status, data, err := c.do(ctx, http.MethodDelete, "/watch-plans/"+url.PathEscape(id), body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// StartWatchPlan starts a bot from a watch plan.
func (c *Client) StartWatchPlan(ctx context.Context, id string, price float64) (map[string]any, error) {
	body := map[string]any{}
	if price > 0 {
		body["price"] = price
	}
	status, data, err := c.do(ctx, http.MethodPost, "/watch-plans/"+url.PathEscape(id)+"/start", body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// AgentReviewStatus returns the periodic review scheduler status.
func (c *Client) AgentReviewStatus(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/agent/review")
}

// SetAgentReviewSettings updates periodic review settings.
func (c *Client) SetAgentReviewSettings(ctx context.Context, settings map[string]any) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPut, "/agent/review/settings", settings)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// RunAgentReview requests an immediate manual review.
func (c *Client) RunAgentReviewNow(ctx context.Context) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/agent/review/run", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusAccepted && status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// PortfolioStats returns account-level portfolio statistics in USDT.
func (c *Client) PortfolioStats(ctx context.Context, period string) (map[string]any, error) {
	q := url.Values{}
	if strings.TrimSpace(period) != "" {
		q.Set("period", strings.TrimSpace(period))
	}
	path := "/portfolio/stats"
	if e := q.Encode(); e != "" {
		path += "?" + e
	}
	return c.getJSON(ctx, path)
}

// SetPortfolioBaseline sets or rebases the persisted portfolio starting value.
func (c *Client) SetPortfolioBaseline(ctx context.Context, equity float64, startedAt, note string, rebase bool) (map[string]any, error) {
	body := map[string]any{"rebase": rebase}
	if equity > 0 {
		body["equity"] = equity
	}
	if startedAt != "" {
		body["startedAt"] = startedAt
	}
	if note != "" {
		body["note"] = note
	}
	status, data, err := c.do(ctx, http.MethodPut, "/portfolio/baseline", body)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// StopAgentAnalysis interrupts the active automatic or manual chat/review run.
func (c *Client) StopAgentAnalysis(ctx context.Context) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/agent/review/stop", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// AllocateBase market-buys base with quote from the free quote budget.
func (c *Client) AllocateBase(ctx context.Context, symbol string, quoteAmount float64) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/base/allocate", map[string]any{"symbol": symbol, "quoteAmount": quoteAmount})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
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
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if id := DecisionIDFromContext(ctx); id > 0 {
		req.Header.Set("X-Decision-ID", strconv.FormatInt(id, 10))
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

// FlattenBot closes a bot position via market order and stops the bot.
func (c *Client) FlattenBot(ctx context.Context, id string) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/bots/"+id+"/flatten", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// ClosePositions flattens all bots (without engaging the halt switch).
func (c *Client) ClosePositions(ctx context.Context) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/close-positions", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusBadRequest {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	if status != http.StatusOK {
		if e, _ := out["error"].(string); e != "" {
			return out, fmt.Errorf("%s", e)
		}
		return out, apiError(status, data)
	}
	return out, nil
}

// EmergencyFlatten halts trading and closes all positions.
func (c *Client) EmergencyFlatten(ctx context.Context) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/emergency-flatten", map[string]any{})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK && status != http.StatusBadRequest {
		return nil, apiError(status, data)
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	if status != http.StatusOK {
		if e, _ := out["error"].(string); e != "" {
			return out, fmt.Errorf("%s", e)
		}
		return out, apiError(status, data)
	}
	return out, nil
}

// ResumeTrading disengages the kill switch and returns the previous halt info.
func (c *Client) ResumeTrading(ctx context.Context, reason string) (any, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/resume", map[string]any{"reason": reason, "actor": "agent"})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// Balances returns all non-zero account balances with role/reservation info.
func (c *Client) Balances(ctx context.Context) (any, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/balances", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out any
	_ = json.Unmarshal(data, &out)
	return out, nil
}

// RecenterBot asks a grid bot to cancel orders and restart centered at the
// current market price.
func (c *Client) RecenterBot(ctx context.Context, id string) error {
	status, data, err := c.do(ctx, http.MethodPost, "/bots/"+id+"/recenter", map[string]any{})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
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

func (c *Client) BotTicks(ctx context.Context, id string, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	return c.getJSON(ctx, fmt.Sprintf("/bots/%s/ticks?limit=%d", url.PathEscape(id), limit))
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
	_, err := c.ReportDecisionID(ctx, summary, rationale, action, "", "")
	return err
}

// ReportDecisionID records a decision with optional agent/session identity and
// returns the assigned decision id.
func (c *Client) ReportDecisionID(ctx context.Context, summary, rationale, action, agent, session string) (int64, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/agent/decision", map[string]any{
		"summary": summary, "rationale": rationale, "action": action, "agent": agent, "session": session,
	})
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		return 0, apiError(status, data)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(data, &out)
	return out.ID, nil
}

// RecordAgentAction persists a traced MCP tool invocation.
func (c *Client) RecordAgentAction(ctx context.Context, in AgentActionInput) (int64, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/agent/actions", in)
	if err != nil {
		return 0, err
	}
	if status != http.StatusOK {
		return 0, apiError(status, data)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(data, &out)
	return out.ID, nil
}

// AgentActions returns recent traced agent tool invocations.
func (c *Client) AgentActions(ctx context.Context, decisionID int64, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if decisionID > 0 {
		q.Set("decision_id", fmt.Sprintf("%d", decisionID))
	}
	return c.getJSON(ctx, "/agent/actions?"+q.Encode())
}

// Market analytics.

type MarketStats struct {
	Symbol     string  `json:"symbol"`
	LastPrice  float64 `json:"lastPrice"`
	Volatility float64 `json:"volatility"`
	ATR        float64 `json:"atr"`
	TrendPct   float64 `json:"trendPct"`
	RangePct   float64 `json:"rangePct"`
	Volume     float64 `json:"volume"`
	Bars       int     `json:"bars"`
}

type Kline struct {
	OpenTime time.Time `json:"OpenTime"`
	Open     float64   `json:"Open"`
	High     float64   `json:"High"`
	Low      float64   `json:"Low"`
	Close    float64   `json:"Close"`
	Volume   float64   `json:"Volume"`
}

type BacktestParams struct {
	Symbol      string         `json:"symbol"`
	Strategy    string         `json:"strategy,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
	Interval    string         `json:"interval,omitempty"`
	Limit       int            `json:"limit,omitempty"`
	Regime      string         `json:"regime,omitempty"`
	BudgetQuote float64        `json:"budgetQuote,omitempty"`
	BudgetBase  float64        `json:"budgetBase,omitempty"`
	PriceRange  float64        `json:"priceRange,omitempty"`
	GridSize    int            `json:"gridSize,omitempty"`
	TradeAmount float64        `json:"tradeAmount,omitempty"`
	Fee         float64        `json:"fee,omitempty"`
}

type BacktestResult struct {
	Strategy          string `json:"strategy,omitempty"`
	RoundTrips        int
	Wins              int
	WinRate           float64
	RealizedPnL       float64
	AvgPerTrip        float64
	MaxDrawdown       float64
	MaxDrawdownPct    float64
	FinalEquity       float64
	Profit            float64
	ReturnPct         float64
	Fees              float64
	ProtectionShifts  int
	ProtectionPauses  int
	ProtectionResumes int
	Bars              int
}

func (c *Client) Symbols(ctx context.Context) ([]string, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/symbols", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out struct {
		Symbols []string `json:"symbols"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out.Symbols, nil
}

func (c *Client) MarketStats(ctx context.Context, symbol, interval string, limit int) (MarketStats, error) {
	q := url.Values{}
	q.Set("symbol", symbol)
	if interval != "" {
		q.Set("interval", interval)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	status, data, err := c.do(ctx, http.MethodGet, "/market/stats?"+q.Encode(), nil)
	if err != nil {
		return MarketStats{}, err
	}
	if status != http.StatusOK {
		return MarketStats{}, apiError(status, data)
	}
	var out MarketStats
	if err := json.Unmarshal(data, &out); err != nil {
		return MarketStats{}, err
	}
	return out, nil
}

func (c *Client) MarketForecast(ctx context.Context, symbol, interval string, limit int, feeRate float64, gridSize int) (forecast.Forecast, error) {
	q := url.Values{}
	q.Set("symbol", symbol)
	if interval != "" {
		q.Set("interval", interval)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	if feeRate > 0 {
		q.Set("feeRate", fmt.Sprintf("%g", feeRate))
	}
	if gridSize > 0 {
		q.Set("gridSize", fmt.Sprintf("%d", gridSize))
	}
	status, data, err := c.do(ctx, http.MethodGet, "/market/forecast?"+q.Encode(), nil)
	if err != nil {
		return forecast.Forecast{}, err
	}
	if status != http.StatusOK {
		return forecast.Forecast{}, apiError(status, data)
	}
	var out forecast.Forecast
	if err := json.Unmarshal(data, &out); err != nil {
		return forecast.Forecast{}, err
	}
	return out, nil
}

func (c *Client) NewsSentiment(ctx context.Context, symbol string, windowHours int) (news.Summary, error) {
	q := url.Values{}
	if symbol != "" {
		q.Set("symbol", symbol)
	}
	if windowHours > 0 {
		q.Set("windowHours", fmt.Sprintf("%d", windowHours))
	}
	status, data, err := c.do(ctx, http.MethodGet, "/news/sentiment?"+q.Encode(), nil)
	if err != nil {
		return news.Summary{}, err
	}
	if status != http.StatusOK {
		return news.Summary{}, apiError(status, data)
	}
	var out news.Summary
	if err := json.Unmarshal(data, &out); err != nil {
		return news.Summary{}, err
	}
	return out, nil
}

func (c *Client) getJSON(ctx context.Context, path string) (map[string]any, error) {
	status, data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Status returns the daemon observability status snapshot.
func (c *Client) Status(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/status")
}

// Reconcile returns the latest expected-vs-actual balance snapshot.
func (c *Client) Reconcile(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/reconcile")
}

// Audit returns recent audit records.
func (c *Client) Audit(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	return c.getJSON(ctx, fmt.Sprintf("/audit?limit=%d", limit))
}

// Trades returns recent fills, optionally filtered by bot id.
func (c *Client) Trades(ctx context.Context, botID string, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if botID != "" {
		q.Set("bot", botID)
	}
	return c.getJSON(ctx, "/trades?"+q.Encode())
}

// TradesFiltered queries /trades with arbitrary filter params.
func (c *Client) TradesFiltered(ctx context.Context, params map[string]string) (map[string]any, error) {
	q := url.Values{}
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	path := "/trades"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	return c.getJSON(ctx, path)
}

// EquityTotals returns aggregated account equity history.
func (c *Client) EquityTotals(ctx context.Context, limit int) (map[string]any, error) {
	return c.EquityTotalsFiltered(ctx, limit, "", "", 0)
}

// EquityTotalsFiltered returns equity totals filtered by time range and
// optionally downsampled to points entries.
func (c *Client) EquityTotalsFiltered(ctx context.Context, limit int, from, to string, points int) (map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	q := url.Values{}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if from != "" {
		q.Set("from", from)
	}
	if to != "" {
		q.Set("to", to)
	}
	if points > 0 {
		q.Set("points", fmt.Sprintf("%d", points))
	}
	return c.getJSON(ctx, "/equity/totals?"+q.Encode())
}

// BotEquity returns equity history for a single bot.
func (c *Client) BotEquity(ctx context.Context, botID string, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 200
	}
	return c.getJSON(ctx, fmt.Sprintf("/bots/%s/equity?limit=%d", url.PathEscape(botID), limit))
}

// Strategies returns the registered strategy catalog.
func (c *Client) Strategies(ctx context.Context) (map[string]any, error) {
	return c.getJSON(ctx, "/strategies")
}

// Decisions returns recent agent decisions.
func (c *Client) Decisions(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	return c.getJSON(ctx, fmt.Sprintf("/decisions?limit=%d", limit))
}

func (c *Client) Klines(ctx context.Context, symbol, interval string, limit int) ([]Kline, error) {
	q := url.Values{}
	q.Set("symbol", symbol)
	if interval != "" {
		q.Set("interval", interval)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	status, data, err := c.do(ctx, http.MethodGet, "/klines?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(status, data)
	}
	var out struct {
		Klines []Kline `json:"klines"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out.Klines, nil
}

func (c *Client) Backtest(ctx context.Context, p BacktestParams) (BacktestResult, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/backtest", p)
	if err != nil {
		return BacktestResult{}, err
	}
	if status != http.StatusOK {
		return BacktestResult{}, apiError(status, data)
	}
	var out BacktestResult
	if err := json.Unmarshal(data, &out); err != nil {
		return BacktestResult{}, err
	}
	return out, nil
}

type Portfolio struct {
	Bots          int     `json:"bots"`
	TotalNetWorth float64 `json:"totalNetWorth"`
	Realized      float64 `json:"realized"`
	Unrealized    float64 `json:"unrealized"`
}

type RiskLimits struct {
	MaxBots              int     `json:"maxBots"`
	MaxPerBotBudget      float64 `json:"maxPerBotBudget"`
	MaxTotalBudgetPct    float64 `json:"maxTotalBudgetPct"`
	MaxPairExposure      float64 `json:"maxPairExposure"`
	GlobalMaxDrawdownPct float64 `json:"globalMaxDrawdownPct"`
}

func (c *Client) UpdateBot(ctx context.Context, id string, params map[string]any, startPrice float64) error {
	status, data, err := c.do(ctx, http.MethodPatch, "/bots/"+id, map[string]any{
		"params": params, "startPrice": startPrice,
	})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, data)
	}
	return nil
}

func (c *Client) Portfolio(ctx context.Context) (Portfolio, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/portfolio", nil)
	if err != nil {
		return Portfolio{}, err
	}
	if status != http.StatusOK {
		return Portfolio{}, apiError(status, data)
	}
	var out Portfolio
	if err := json.Unmarshal(data, &out); err != nil {
		return Portfolio{}, err
	}
	return out, nil
}

func (c *Client) RiskLimits(ctx context.Context) (RiskLimits, error) {
	status, data, err := c.do(ctx, http.MethodGet, "/settings/risk", nil)
	if err != nil {
		return RiskLimits{}, err
	}
	if status != http.StatusOK {
		return RiskLimits{}, apiError(status, data)
	}
	var out RiskLimits
	if err := json.Unmarshal(data, &out); err != nil {
		return RiskLimits{}, err
	}
	return out, nil
}

func (c *Client) SetRiskLimits(ctx context.Context, l RiskLimits) error {
	status, data, err := c.do(ctx, http.MethodPut, "/settings/risk", l)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError(status, data)
	}
	return nil
}
