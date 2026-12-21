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
	Symbol      string  `json:"symbol"`
	Interval    string  `json:"interval,omitempty"`
	Limit       int     `json:"limit,omitempty"`
	PriceRange  float64 `json:"priceRange"`
	GridSize    int     `json:"gridSize"`
	TradeAmount float64 `json:"tradeAmount"`
	Fee         float64 `json:"fee,omitempty"`
}

type BacktestResult struct {
	RoundTrips  int
	Wins        int
	WinRate     float64
	RealizedPnL float64
	AvgPerTrip  float64
	MaxDrawdown float64
	FinalEquity float64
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

// EquityTotals returns aggregated account equity history.
func (c *Client) EquityTotals(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	return c.getJSON(ctx, fmt.Sprintf("/equity/totals?limit=%d", limit))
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
