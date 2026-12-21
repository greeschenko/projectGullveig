package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/mcpbridge"
)

// Options configures agent identity attached to traced tool calls.
type Options struct {
	Agent   string
	Session string
}

// New builds an MCP server whose tools are backed by the given daemon client.
func New(client *mcpbridge.Client) *server.MCPServer {
	return NewWithOptions(client, Options{Agent: "mcp-agent"})
}

type agentInfoKey struct{}

type agentInfo struct {
	agent, session string
}

func agentInfoFromContext(ctx context.Context) agentInfo {
	if v, ok := ctx.Value(agentInfoKey{}).(agentInfo); ok {
		return v
	}
	return agentInfo{}
}

func isMutatingTool(name string) bool {
	switch name {
	case "start_bot", "stop_bot", "update_bot_params", "recenter_bot", "emergency_stop", "set_risk_limits":
		return true
	}
	return false
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	}
	return 0
}

func sanitizeArgs(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	clean := map[string]any{}
	for k, v := range args {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "token") || strings.Contains(lk, "secret") || strings.Contains(lk, "password") {
			clean[k] = "[redacted]"
			continue
		}
		clean[k] = v
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return fmt.Sprintf("%v", clean)
	}
	return truncateStr(string(b), 4000)
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func resultText(res *mcp.CallToolResult, err error) (text, errText string) {
	if err != nil {
		return "", err.Error()
	}
	var b strings.Builder
	if res != nil {
		for _, c := range res.Content {
			if tc, ok := c.(mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		if res.IsError {
			return b.String(), strings.TrimSpace(b.String())
		}
	}
	return b.String(), ""
}

// NewWithOptions builds an MCP server with agent identity and per-tool tracing.
func NewWithOptions(client *mcpbridge.Client, opts Options) *server.MCPServer {
	if opts.Agent == "" {
		opts.Agent = "mcp-agent"
	}
	s := server.NewMCPServer("gullveig", "1.0.0", server.WithToolCapabilities(false))

	var mu sync.Mutex
	type decisionRef struct {
		id int64
		at time.Time
	}
	lastDecision := map[string]decisionRef{}

	add := func(tool mcp.Tool, handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)) {
		s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			start := time.Now()
			args := req.GetArguments()
			agent, session := opts.Agent, opts.Session
			if v, ok := args["agent"].(string); ok && v != "" {
				agent = v
			}
			if v, ok := args["session"].(string); ok && v != "" {
				session = v
			}
			toolName := req.Params.Name
			decisionID := toInt64(args["decision_id"])
			if toolName == "report_decision" {
				decisionID = 0
			}
			if decisionID == 0 && isMutatingTool(toolName) {
				mu.Lock()
				if d, ok := lastDecision[session]; ok && time.Since(d.at) <= 10*time.Minute {
					decisionID = d.id
				}
				mu.Unlock()
			}
			callCtx := context.WithValue(ctx, agentInfoKey{}, agentInfo{agent: agent, session: session})
			if decisionID > 0 {
				callCtx = mcpbridge.WithDecisionID(callCtx, decisionID)
			}
			res, err := handler(callCtx, req)
			text, errText := resultText(res, err)
			if toolName == "report_decision" && err == nil && res != nil && !res.IsError {
				var parsed struct {
					ID int64 `json:"id"`
				}
				if json.Unmarshal([]byte(text), &parsed) == nil && parsed.ID > 0 {
					decisionID = parsed.ID
					mu.Lock()
					lastDecision[session] = decisionRef{id: parsed.ID, at: time.Now()}
					mu.Unlock()
				}
			}
			// Best-effort tracing; never fails the tool call itself.
			lctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = client.RecordAgentAction(lctx, mcpbridge.AgentActionInput{
				Agent: agent, Session: session, DecisionID: decisionID, Tool: toolName,
				Args: sanitizeArgs(args), Result: truncateStr(text, 4000), Error: truncateStr(errText, 1000),
				DurationMS: time.Since(start).Milliseconds(), Mutating: isMutatingTool(toolName),
			})
			cancel()
			return res, err
		})
	}

	// ---- trading control ----

	add(mcp.NewTool("start_bot",
		mcp.WithDescription("Start a trading bot for a symbol with the given strategy and budget."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair, e.g. ETHUSDT")),
		mcp.WithString("strategy", mcp.Description("Strategy name (default: grid)")),
		mcp.WithNumber("budgetQuote", mcp.Description("Quote-asset budget to allocate")),
		mcp.WithNumber("budgetBase", mcp.Description("Base-asset budget to allocate")),
		mcp.WithNumber("startPrice", mcp.Description("Initial price for the grid center")),
		mcp.WithNumber("intervalSeconds", mcp.Description("Tick interval in seconds (default 15)")),
		mcp.WithNumber("priceRange", mcp.Description("Grid width (grid strategy)")),
		mcp.WithNumber("gridSize", mcp.Description("Number of grid steps (grid strategy)")),
		mcp.WithNumber("tradeAmount", mcp.Description("Base qty per order (grid strategy)")),
		mcp.WithNumber("maxLoss", mcp.Description("Grid protection: shift on drawdown above this USDT amount (used when maxLossPct is 0)")),
		mcp.WithNumber("maxLossPct", mcp.Description("Grid protection: shift on drawdown above this % of starting value (0 disables)")),
		mcp.WithNumber("maxShifts", mcp.Description("Grid protection: max shifts before pausing (0 = unlimited)")),
		mcp.WithNumber("pauseDuration", mcp.Description("Grid protection: pause duration in seconds")),
		mcp.WithNumber("priceChangeThreshold", mcp.Description("Grid protection: relative move from pause price to resume (0.003 = 0.3%)")),
		mcp.WithNumber("shiftThresholdMultiplier", mcp.Description("Grid protection: recenter when |price-center| exceeds multiplier*priceRange")),
		mcp.WithNumber("minShiftInterval", mcp.Description("Grid protection: min seconds between loss-driven shifts")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		params := map[string]any{}
		if v := req.GetFloat("priceRange", 0); v > 0 {
			params["priceRange"] = v
		}
		if v := req.GetFloat("gridSize", 0); v > 0 {
			params["gridSize"] = v
		}
		if v := req.GetFloat("tradeAmount", 0); v > 0 {
			params["tradeAmount"] = v
		}
		for _, k := range []string{"maxLoss", "maxLossPct", "maxShifts", "pauseDuration", "priceChangeThreshold", "shiftThresholdMultiplier", "minShiftInterval"} {
			if v := req.GetFloat(k, -1); v >= 0 {
				params[k] = v
			}
		}
		id, err := client.StartBot(ctx, mcpbridge.StartBotParams{
			Symbol:          symbol,
			Strategy:        req.GetString("strategy", "grid"),
			Params:          params,
			BudgetQuote:     req.GetFloat("budgetQuote", 0),
			BudgetBase:      req.GetFloat("budgetBase", 0),
			IntervalSeconds: req.GetFloat("intervalSeconds", 15),
			StartPrice:      req.GetFloat("startPrice", 0),
		})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf("started bot %s on %s", id, symbol)), nil
	})

	add(mcp.NewTool("stop_bot",
		mcp.WithDescription("Stop a running bot by id."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id, e.g. bot-1")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		if err := client.StopBot(ctx, id); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("stopped " + id), nil
	})

	add(mcp.NewTool("recenter_bot",
		mcp.WithDescription("Recenter a grid bot immediately: cancel its orders, clear any protection pause, reset the shift count and place a fresh grid at the current price."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id, e.g. bot-1")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		if err := client.RecenterBot(ctx, id); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("recentered " + id), nil
	})

	add(mcp.NewTool("list_bots",
		mcp.WithDescription("List all bots and their status."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		bots, err := client.ListBots(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(bots)
	})

	add(mcp.NewTool("get_bot_status",
		mcp.WithDescription("Get a single bot's status."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		bot, err := client.GetBot(ctx, id)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(bot)
	})

	add(mcp.NewTool("get_budget",
		mcp.WithDescription("Get reserved/available budget across all bots."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b, err := client.Budget(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(b)
	})

	add(mcp.NewTool("emergency_stop",
		mcp.WithDescription("Stop all bots immediately (kill switch)."),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := client.EmergencyStop(ctx); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("all bots stopped"), nil
	})

	add(mcp.NewTool("report_decision",
		mcp.WithDescription("Publish a trading decision and its rationale to the dashboard feed."),
		mcp.WithString("summary", mcp.Required(), mcp.Description("Short summary of the decision")),
		mcp.WithString("rationale", mcp.Description("Why this decision was made")),
		mcp.WithString("action", mcp.Description("Action taken, e.g. start_bot")),
		mcp.WithString("agent", mcp.Description("Agent identifier (defaults to server -agent flag)")),
		mcp.WithString("session", mcp.Description("Agent session identifier")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		summary, err := req.RequireString("summary")
		if err != nil {
			return mcp.NewToolResultError("summary is required"), nil
		}
		info := agentInfoFromContext(ctx)
		id, err := client.ReportDecisionID(ctx, summary, req.GetString("rationale", ""), req.GetString("action", ""), info.agent, info.session)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(map[string]any{"status": "recorded", "id": id})
	})

	// ---- market analytics ----

	add(mcp.NewTool("list_strategies",
		mcp.WithDescription("List registered trading strategies with parameter schemas and defaults."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.Strategies(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("list_symbols",
		mcp.WithDescription("List tradable symbols available for analysis and trading."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		syms, err := client.Symbols(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(syms)
	})

	add(mcp.NewTool("get_market_stats",
		mcp.WithDescription("Get volatility/ATR/trend/range/volume stats for a symbol."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair, e.g. ETHUSDT")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("limit", mcp.Description("Number of candles (default 200)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		stats, err := client.MarketStats(ctx, symbol, req.GetString("interval", "1h"), req.GetInt("limit", 200))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(stats)
	})

	add(mcp.NewTool("get_market_forecast",
		mcp.WithDescription("Causal volatility/regime/direction forecast from recent candles: regime, grid viability, suggested grid range, direction score."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair, e.g. ETHUSDT")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("limit", mcp.Description("Number of candles (default 200)")),
		mcp.WithNumber("feeRate", mcp.Description("Per-side fee fraction (default 0.001)")),
		mcp.WithNumber("gridSize", mcp.Description("Grid steps for suggested range (default 20)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		fc, err := client.MarketForecast(ctx, symbol,
			req.GetString("interval", "1h"), req.GetInt("limit", 200),
			req.GetFloat("feeRate", 0.001), req.GetInt("gridSize", 20))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(fc)
	})

	add(mcp.NewTool("get_news_sentiment",
		mcp.WithDescription("Aggregate public RSS crypto news sentiment/events/headlines for a symbol (cached)."),
		mcp.WithString("symbol", mcp.Description("Trading pair, e.g. ETHUSDT (omit for market-wide)")),
		mcp.WithNumber("windowHours", mcp.Description("Lookback window in hours (default 24)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		sum, err := client.NewsSentiment(ctx, req.GetString("symbol", ""), req.GetInt("windowHours", 24))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(sum)
	})

	add(mcp.NewTool("get_status",
		mcp.WithDescription("Get observability status: budgets, risk usage/drawdown, halted state, reconcile drift, recent alerts."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		st, err := client.Status(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(st)
	})

	add(mcp.NewTool("get_reconcile",
		mcp.WithDescription("Get latest expected-vs-actual account balances and drift."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.Reconcile(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_audit",
		mcp.WithDescription("Get recent audit log entries."),
		mcp.WithNumber("limit", mcp.Description("Max entries (default 50)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.Audit(ctx, req.GetInt("limit", 50))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_trades",
		mcp.WithDescription("Get recent filled trades, optionally filtered by bot id."),
		mcp.WithString("bot", mcp.Description("Bot id (optional)")),
		mcp.WithNumber("limit", mcp.Description("Max entries (default 50)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.Trades(ctx, req.GetString("bot", ""), req.GetInt("limit", 50))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_equity",
		mcp.WithDescription("Get equity history: aggregate totals, or a single bot when bot is set."),
		mcp.WithString("bot", mcp.Description("Bot id (optional; omit for account totals)")),
		mcp.WithNumber("limit", mcp.Description("Max points (default 100)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		bot := req.GetString("bot", "")
		var (
			r   map[string]any
			err error
		)
		if bot != "" {
			r, err = client.BotEquity(ctx, bot, req.GetInt("limit", 100))
		} else {
			r, err = client.EquityTotals(ctx, req.GetInt("limit", 100))
		}
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_decisions",
		mcp.WithDescription("Get recent agent decisions with rationale."),
		mcp.WithNumber("limit", mcp.Description("Max entries (default 50)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.Decisions(ctx, req.GetInt("limit", 50))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_agent_actions",
		mcp.WithDescription("Get recent traced agent tool invocations, optionally filtered by decision_id."),
		mcp.WithNumber("decision_id", mcp.Description("Filter by decision id (optional)")),
		mcp.WithNumber("limit", mcp.Description("Max entries (default 100)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, err := client.AgentActions(ctx, toInt64(req.GetArguments()["decision_id"]), req.GetInt("limit", 100))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(r)
	})

	add(mcp.NewTool("get_klines",
		mcp.WithDescription("Fetch recent candles (OHLCV) for a symbol."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("limit", mcp.Description("Number of candles (default 100)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		ks, err := client.Klines(ctx, symbol, req.GetString("interval", "1h"), req.GetInt("limit", 100))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(ks)
	})

	add(mcp.NewTool("backtest_grid",
		mcp.WithDescription("Backtest grid parameters over recent candles; returns win rate, PnL, drawdown."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair")),
		mcp.WithNumber("priceRange", mcp.Required(), mcp.Description("Grid width")),
		mcp.WithNumber("gridSize", mcp.Required(), mcp.Description("Number of grid steps")),
		mcp.WithNumber("tradeAmount", mcp.Required(), mcp.Description("Base qty per order")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("limit", mcp.Description("Number of candles (default 200)")),
		mcp.WithNumber("fee", mcp.Description("Fee per side (default 0.001)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		res, err := client.Backtest(ctx, mcpbridge.BacktestParams{
			Symbol:      symbol,
			Interval:    req.GetString("interval", "1h"),
			Limit:       req.GetInt("limit", 200),
			PriceRange:  req.GetFloat("priceRange", 0),
			GridSize:    req.GetInt("gridSize", 0),
			TradeAmount: req.GetFloat("tradeAmount", 0),
			Fee:         req.GetFloat("fee", 0.001),
		})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("update_bot_params",
		mcp.WithDescription("Update a running bot's params (stops and restarts it with the same budget)."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id")),
		mcp.WithNumber("priceRange", mcp.Description("New grid width")),
		mcp.WithNumber("gridSize", mcp.Description("New grid steps")),
		mcp.WithNumber("tradeAmount", mcp.Description("New base qty per order")),
		mcp.WithNumber("maxLoss", mcp.Description("Grid protection: max loss before shifting (USDT, 0 disables)")),
		mcp.WithNumber("maxLossPct", mcp.Description("Grid protection: max loss before shifting (% of starting value, 0 disables)")),
		mcp.WithNumber("maxShifts", mcp.Description("Grid protection: max shifts before pausing (0 = unlimited)")),
		mcp.WithNumber("pauseDuration", mcp.Description("Grid protection: pause duration in seconds")),
		mcp.WithNumber("priceChangeThreshold", mcp.Description("Grid protection: resume price move threshold")),
		mcp.WithNumber("shiftThresholdMultiplier", mcp.Description("Grid protection: recenter multiplier of priceRange")),
		mcp.WithNumber("minShiftInterval", mcp.Description("Grid protection: min seconds between shifts")),
		mcp.WithNumber("startPrice", mcp.Description("Grid center price (default: current)")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		params := map[string]any{}
		if v := req.GetFloat("priceRange", 0); v > 0 {
			params["priceRange"] = v
		}
		if v := req.GetFloat("gridSize", 0); v > 0 {
			params["gridSize"] = v
		}
		if v := req.GetFloat("tradeAmount", 0); v > 0 {
			params["tradeAmount"] = v
		}
		for _, k := range []string{"maxLoss", "maxLossPct", "maxShifts", "pauseDuration", "priceChangeThreshold", "shiftThresholdMultiplier", "minShiftInterval"} {
			if v := req.GetFloat(k, -1); v >= 0 {
				params[k] = v
			}
		}
		if err := client.UpdateBot(ctx, id, params, req.GetFloat("startPrice", 0)); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("updated " + id), nil
	})

	add(mcp.NewTool("get_portfolio",
		mcp.WithDescription("Get aggregate portfolio: net worth, realized and unrealized PnL."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		p, err := client.Portfolio(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(p)
	})

	add(mcp.NewTool("get_risk_limits",
		mcp.WithDescription("Get current global risk limits."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		l, err := client.RiskLimits(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(l)
	})

	add(mcp.NewTool("set_risk_limits",
		mcp.WithDescription("Set global risk limits (guardrails + auto drawdown breaker)."),
		mcp.WithNumber("maxBots", mcp.Description("Max concurrent bots")),
		mcp.WithNumber("maxPerBotBudget", mcp.Description("Max quote budget per bot")),
		mcp.WithNumber("maxTotalBudgetPct", mcp.Description("Max fraction of total quote reserved (0..1)")),
		mcp.WithNumber("maxPairExposure", mcp.Description("Max total quote budget per symbol")),
		mcp.WithNumber("globalMaxDrawdownPct", mcp.Description("Auto-stop when aggregate drawdown exceeds %")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		lim := mcpbridge.RiskLimits{
			MaxBots:              req.GetInt("maxBots", 0),
			MaxPerBotBudget:      req.GetFloat("maxPerBotBudget", 0),
			MaxTotalBudgetPct:    req.GetFloat("maxTotalBudgetPct", 0),
			MaxPairExposure:      req.GetFloat("maxPairExposure", 0),
			GlobalMaxDrawdownPct: req.GetFloat("globalMaxDrawdownPct", 0),
		}
		if err := client.SetRiskLimits(ctx, lim); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(lim)
	})

	add(mcp.NewTool("suggest_grid",
		mcp.WithDescription("Suggest a fee-aware grid step/priceRange from ATR and per-side fees."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("gridSize", mcp.Description("Grid steps (default 20)")),
		mcp.WithNumber("feeRate", mcp.Description("Per-side fee fraction (default 0.001)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		interval := req.GetString("interval", "1h")
		gridSize := req.GetInt("gridSize", 20)
		fee := req.GetFloat("feeRate", 0.001)
		stats, err := client.MarketStats(ctx, symbol, interval, 200)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		be := market.BreakEvenStep(stats.LastPrice, fee)
		step := market.SuggestStep(stats.LastPrice, stats.ATR, fee)
		viable := stats.ATR >= be*1.05
		return jsonResult(map[string]any{
			"symbol":        symbol,
			"lastPrice":     stats.LastPrice,
			"atr":           stats.ATR,
			"feeRate":       fee,
			"breakEvenStep": be,
			"step":          step,
			"gridSize":      gridSize,
			"priceRange":    step * float64(gridSize),
			"viable":        viable,
		})
	})

	return s
}

func jsonResult(v any) (*mcp.CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to encode result", err), nil
	}
	return mcp.NewToolResultText(string(data)), nil
}
