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
	case "start_bot", "stop_bot", "update_bot_params", "recenter_bot", "emergency_stop", "set_risk_limits", "resume_trading", "clear_halt", "flatten_bot", "close_positions", "emergency_flatten", "allocate_base", "set_automation_rules", "set_strategy_templates", "apply_template", "delete_template",
		"create_watch_plan", "update_watch_plan", "cancel_watch_plan", "start_watch_plan", "set_agent_review_settings", "run_agent_review", "stop_agent_analysis", "set_portfolio_baseline":
		return true
	}
	return false
}

func argFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

func argBool(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(b))
		return parsed, err == nil
	}
	return false, false
}

var strategyParamNames = []string{
	// grid + grid protection
	"priceRange", "gridSize", "tradeAmount",
	"maxLoss", "maxLossPct", "maxShifts", "pauseDuration", "priceChangeThreshold",
	"shiftThresholdMultiplier", "minShiftInterval",
	// momentum
	"fastTicks", "slowTicks", "tradeQuote", "thresholdPct",
	// dca
	"buyQuote", "dropStepPct", "takeProfitPct",
	// guarded grid
	"lookback", "maxTrendPct", "maxVolPct",
}

func strategyParamsFromRequest(req mcp.CallToolRequest) map[string]any {
	args := req.GetArguments()
	params := map[string]any{}
	for _, name := range strategyParamNames {
		raw, ok := args[name]
		if !ok || raw == nil {
			continue
		}
		if v, ok := argFloat(raw); ok && v >= 0 {
			params[name] = v
		}
	}
	if raw, ok := args["buyOnInit"]; ok && raw != nil {
		if b, ok := argBool(raw); ok {
			params["buyOnInit"] = b
		}
	}
	return params
}

func watchParamsFromRequest(req mcp.CallToolRequest) (map[string]any, error) {
	params := strategyParamsFromRequest(req)
	if raw, ok := req.GetArguments()["params_json"].(string); ok && strings.TrimSpace(raw) != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(raw), &extra); err != nil {
			return nil, fmt.Errorf("params_json must be a JSON object: %w", err)
		}
		if extra == nil {
			return nil, fmt.Errorf("params_json must be a JSON object")
		}
		for k, v := range extra {
			params[k] = v
		}
	}
	return params, nil
}

func watchConditionsFromRequest(req mcp.CallToolRequest) (map[string]any, bool, error) {
	args := req.GetArguments()
	cond := map[string]any{}
	if raw, ok := args["conditions_json"].(string); ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cond); err != nil {
			return nil, false, fmt.Errorf("conditions_json must be a JSON object: %w", err)
		}
		if cond == nil {
			return nil, false, fmt.Errorf("conditions_json must be a JSON object")
		}
	}
	present := len(cond) > 0
	if raw, ok := args["regime"]; ok && raw != nil {
		var parts []string
		switch v := raw.(type) {
		case string:
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					parts = append(parts, p)
				}
			}
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					if s = strings.TrimSpace(s); s != "" {
						parts = append(parts, s)
					}
				}
			}
		}
		if len(parts) > 0 {
			cond["regime"] = parts
			present = true
		}
	}
	for _, name := range []string{
		"minAtr", "maxAtr", "minAbsTrendPct", "maxAbsTrendPct",
		"minVolatility", "maxVolatility", "minVolPercentile", "maxVolPercentile",
		"minRangePct", "maxRangePct", "confirmChecks",
	} {
		if _, ok := args[name]; ok {
			if v, ok := argFloat(args[name]); ok {
				cond[name] = v
				present = true
			}
		}
	}
	return cond, present, nil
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
		mcp.WithNumber("fastTicks", mcp.Description("Momentum: fast SMA window in ticks")),
		mcp.WithNumber("slowTicks", mcp.Description("Momentum: slow SMA window in ticks")),
		mcp.WithNumber("tradeQuote", mcp.Description("Momentum: quote amount per entry")),
		mcp.WithNumber("thresholdPct", mcp.Description("Momentum: crossover buffer %")),
		mcp.WithNumber("buyQuote", mcp.Description("DCA: quote spent per buy")),
		mcp.WithNumber("dropStepPct", mcp.Description("DCA: drop % from last fill before next buy")),
		mcp.WithNumber("takeProfitPct", mcp.Description("DCA: take-profit % above average entry")),
		mcp.WithBoolean("buyOnInit", mcp.Description("DCA: place first buy immediately (default true)")),
		mcp.WithBoolean("autoBuyBase", mcp.Description("If true and base budget is insufficient, market-buy missing base with free quote before starting (e.g. grid sell side)")),
		mcp.WithNumber("lookback", mcp.Description("Guarded grid: ticks used for trend/volatility guard")),
		mcp.WithNumber("maxTrendPct", mcp.Description("Guarded grid: pause above trend % over lookback")),
		mcp.WithNumber("maxVolPct", mcp.Description("Guarded grid: pause above per-tick volatility %")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		params := strategyParamsFromRequest(req)
		autoBuy, _ := argBool(req.GetArguments()["autoBuyBase"])
		id, err := client.StartBot(ctx, mcpbridge.StartBotParams{
			Symbol:          symbol,
			Strategy:        req.GetString("strategy", "grid"),
			Params:          params,
			BudgetQuote:     req.GetFloat("budgetQuote", 0),
			BudgetBase:      req.GetFloat("budgetBase", 0),
			IntervalSeconds: req.GetFloat("intervalSeconds", 15),
			StartPrice:      req.GetFloat("startPrice", 0),
			AutoBuyBase:     autoBuy,
		})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf("started bot %s on %s", id, symbol)), nil
	})

	add(mcp.NewTool("resume_trading",
		mcp.WithDescription("Disengage the kill switch (resume trading) and return the previous halt details. Report a decision first."),
		mcp.WithString("reason", mcp.Description("Reason for resuming trading")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.ResumeTrading(ctx, req.GetString("reason", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("clear_halt",
		mcp.WithDescription("Alias for resume_trading: clear the trading halt/kill switch."),
		mcp.WithString("reason", mcp.Description("Reason for clearing the halt")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.ResumeTrading(ctx, req.GetString("reason", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("get_balances",
		mcp.WithDescription("List all non-zero account balances with role (quote/base/untracked), configured/tracked flags and bot reservations."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.Balances(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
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

	add(mcp.NewTool("flatten_bot",
		mcp.WithDescription("Cancel a bot's orders, market-sell its base position to close it, settle PnL/fees and stop/archive the bot."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id or run id")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		res, err := client.FlattenBot(ctx, id)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("close_positions",
		mcp.WithDescription("Close all bot positions and stop all bots without engaging the kill switch."),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.ClosePositions(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("emergency_flatten",
		mcp.WithDescription("Engage the kill switch, cancel all orders, close all bot positions (market sell) and halt trading."),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.EmergencyFlatten(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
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

	add(mcp.NewTool("allocate_base",
		mcp.WithDescription("Market-buy base asset using free quote budget (to fund grid sell side); returns executed qty/price/fee and available balances."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair, e.g. SUIUSDT")),
		mcp.WithNumber("quoteAmount", mcp.Required(), mcp.Description("Quote amount to spend")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		q := req.GetFloat("quoteAmount", 0)
		res, err := client.AllocateBase(ctx, symbol, q)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("list_strategy_templates",
		mcp.WithDescription("List saved strategy parameter templates."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.ListTemplates(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("set_strategy_templates",
		mcp.WithDescription("Replace saved strategy templates. templates_json is a JSON array, e.g. [{'name':'eth-grid','strategy':'grid','symbol':'ETHUSDT','params':{...},'budgetQuote':300,'budgetBase':0.1}]."),
		mcp.WithString("templates_json", mcp.Required(), mcp.Description("JSON array of templates")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw, err := req.RequireString("templates_json")
		if err != nil {
			return mcp.NewToolResultError("templates_json is required"), nil
		}
		res, err := client.PutTemplates(ctx, raw)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("apply_template",
		mcp.WithDescription("Start a bot from a saved strategy template (optionally override symbol/budget/startPrice)."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Template name")),
		mcp.WithString("symbol", mcp.Description("Override symbol")),
		mcp.WithNumber("budgetQuote", mcp.Description("Override quote budget")),
		mcp.WithNumber("budgetBase", mcp.Description("Override base budget")),
		mcp.WithNumber("startPrice", mcp.Description("Override start price")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, err := req.RequireString("name")
		if err != nil {
			return mcp.NewToolResultError("name is required"), nil
		}
		res, err := client.ApplyTemplate(ctx, name, req.GetString("symbol", ""), req.GetFloat("budgetQuote", 0), req.GetFloat("budgetBase", 0), req.GetFloat("startPrice", 0))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("delete_template",
		mcp.WithDescription("Delete a saved strategy template by name."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Template name")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, err := req.RequireString("name")
		if err != nil {
			return mcp.NewToolResultError("name is required"), nil
		}
		if err := client.DeleteTemplate(ctx, name); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("deleted template " + name), nil
	})

	add(mcp.NewTool("get_portfolio_analytics",
		mcp.WithDescription("Get portfolio analytics for a period: realized net/gross, fees, win rate, avg holding time by run/strategy/symbol."),
		mcp.WithString("period", mcp.Description("day, week, month or all (default day)")),
		mcp.WithString("from", mcp.Description("Custom start RFC3339")),
		mcp.WithString("to", mcp.Description("Custom end RFC3339")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.PortfolioAnalytics(ctx, req.GetString("period", "day"), req.GetString("from", ""), req.GetString("to", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("get_automation_rules",
		mcp.WithDescription("List configured automation rules (regime/ATR/trend conditions -> stop/recenter/halt/switch actions)."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.AutomationRules(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("set_automation_rules",
		mcp.WithDescription("Replace automation rules. rules_json is a JSON array of rule objects, e.g. [{'id':'lowvol','regime':'low_vol','action':'halt','cooldownSeconds':300}]."),
		mcp.WithString("rules_json", mcp.Required(), mcp.Description("JSON array of rules")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw, err := req.RequireString("rules_json")
		if err != nil {
			return mcp.NewToolResultError("rules_json is required"), nil
		}
		res, err := client.SetAutomationRules(ctx, raw)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("evaluate_automation",
		mcp.WithDescription("Evaluate all automation rules once against current market data and return actions/results."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.EvaluateAutomation(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("get_automation_results",
		mcp.WithDescription("Get recent automation rule evaluation/action results."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.AutomationResults(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("list_watch_plans",
		mcp.WithDescription("List persisted watch plans (what we are waiting for before starting a bot) and recent watcher evaluation results."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.WatchPlans(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("create_watch_plan",
		mcp.WithDescription("Create a persisted watch plan describing market conditions to wait for before a bot could start. Observer-only: the 30s watcher evaluates conditions and wakes the agent for an explicit decision (approvalMode=agent_review default) or notifies (notify); it NEVER starts bots itself. Legacy auto is treated as agent_review."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair, e.g. ETHUSDT")),
		mcp.WithString("strategy", mcp.Required(), mcp.Description("Strategy to start when conditions are met, e.g. grid, grid_guarded, dca, momentum")),
		mcp.WithString("params_json", mcp.Description("Optional JSON object of strategy params (merged with individual strategy params)")),
		mcp.WithNumber("budgetQuote", mcp.Description("Quote budget for the bot when started")),
		mcp.WithNumber("budgetBase", mcp.Description("Base budget for the bot when started")),
		mcp.WithBoolean("autoBuyBase", mcp.Description("Buy missing base with free quote before starting (grid sell side)")),
		mcp.WithString("approvalMode", mcp.Description("agent_review (default) or notify; legacy auto is normalized to agent_review and never auto-starts")),
		mcp.WithString("reason", mcp.Description("Why we are waiting / what we expect")),
		mcp.WithString("regime", mcp.Description("Comma-separated regimes that satisfy the plan, e.g. range or range,low_vol; trend matches trend_up/trend_down")),
		mcp.WithString("conditions_json", mcp.Description("Optional JSON object of watch conditions, merged with individual condition fields")),
		mcp.WithNumber("minAtr", mcp.Description("Minimum ATR")),
		mcp.WithNumber("maxAtr", mcp.Description("Maximum ATR")),
		mcp.WithNumber("minAbsTrendPct", mcp.Description("Minimum absolute trend %")),
		mcp.WithNumber("maxAbsTrendPct", mcp.Description("Maximum absolute trend %")),
		mcp.WithNumber("minVolatility", mcp.Description("Minimum realized volatility")),
		mcp.WithNumber("maxVolatility", mcp.Description("Maximum realized volatility")),
		mcp.WithNumber("minVolPercentile", mcp.Description("Minimum volatility percentile (0..1)")),
		mcp.WithNumber("maxVolPercentile", mcp.Description("Maximum volatility percentile (0..1)")),
		mcp.WithNumber("minRangePct", mcp.Description("Minimum range %")),
		mcp.WithNumber("maxRangePct", mcp.Description("Maximum range %")),
		mcp.WithNumber("confirmChecks", mcp.Description("Consecutive matching checks required before ready (default 3)")),
		mcp.WithNumber("expiresInHours", mcp.Description("Plan expiry in hours (default 24)")),
		mcp.WithNumber("priceRange", mcp.Description("Grid width (grid strategy)")),
		mcp.WithNumber("gridSize", mcp.Description("Number of grid steps (grid strategy)")),
		mcp.WithNumber("tradeAmount", mcp.Description("Base qty per order (grid strategy)")),
		mcp.WithNumber("maxLoss", mcp.Description("Grid protection: shift on drawdown above this USDT amount (used when maxLossPct is 0)")),
		mcp.WithNumber("maxLossPct", mcp.Description("Grid protection: shift on drawdown above this % of starting value (0 disables)")),
		mcp.WithNumber("maxShifts", mcp.Description("Grid protection: max shifts before pausing (0 = unlimited)")),
		mcp.WithNumber("pauseDuration", mcp.Description("Grid protection: pause duration in seconds")),
		mcp.WithNumber("priceChangeThreshold", mcp.Description("Grid protection: relative move from pause price to resume")),
		mcp.WithNumber("shiftThresholdMultiplier", mcp.Description("Grid protection: recenter multiplier of priceRange")),
		mcp.WithNumber("minShiftInterval", mcp.Description("Grid protection: min seconds between loss-driven shifts")),
		mcp.WithNumber("fastTicks", mcp.Description("Momentum: fast SMA window in ticks")),
		mcp.WithNumber("slowTicks", mcp.Description("Momentum: slow SMA window in ticks")),
		mcp.WithNumber("tradeQuote", mcp.Description("Momentum: quote amount per entry")),
		mcp.WithNumber("thresholdPct", mcp.Description("Momentum: crossover buffer %")),
		mcp.WithNumber("buyQuote", mcp.Description("DCA: quote spent per buy")),
		mcp.WithNumber("dropStepPct", mcp.Description("DCA: drop % from last fill before next buy")),
		mcp.WithNumber("takeProfitPct", mcp.Description("DCA: take-profit % above average entry")),
		mcp.WithBoolean("buyOnInit", mcp.Description("DCA: place first buy immediately")),
		mcp.WithNumber("lookback", mcp.Description("Guarded grid: ticks used for trend/volatility guard")),
		mcp.WithNumber("maxTrendPct", mcp.Description("Guarded grid: pause above trend % over lookback")),
		mcp.WithNumber("maxVolPct", mcp.Description("Guarded grid: pause above per-tick volatility %")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		strategyName, err := req.RequireString("strategy")
		if err != nil {
			return mcp.NewToolResultError("strategy is required"), nil
		}
		params, err := watchParamsFromRequest(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cond, _, err := watchConditionsFromRequest(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		args := req.GetArguments()
		approval := req.GetString("approvalMode", "agent_review")
		body := map[string]any{
			"symbol": symbol, "strategy": strategyName, "params": params,
			"budgetQuote": req.GetFloat("budgetQuote", 0), "budgetBase": req.GetFloat("budgetBase", 0),
			"approvalMode": approval, "reason": req.GetString("reason", ""), "conditions": cond,
		}
		if v, ok := argBool(args["autoBuyBase"]); ok {
			body["autoBuyBase"] = v
		}
		if hours := req.GetFloat("expiresInHours", 0); hours > 0 {
			body["expiresAt"] = time.Now().UTC().Add(time.Duration(hours * float64(time.Hour))).Format(time.RFC3339)
		}
		res, err := client.CreateWatchPlan(ctx, body)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("update_watch_plan",
		mcp.WithDescription("Update a watching/ready watch plan (budgets, params, conditions, reason, expiry, approval mode). Provided params replace saved params; provided conditions replace the rule set. Decision modes: agent_review or notify (observer-only; auto alias becomes agent_review)."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Watch plan id (wp-...)")),
		mcp.WithString("params_json", mcp.Description("JSON object of strategy params")),
		mcp.WithNumber("budgetQuote", mcp.Description("New quote budget")),
		mcp.WithNumber("budgetBase", mcp.Description("New base budget")),
		mcp.WithBoolean("autoBuyBase", mcp.Description("Buy missing base with free quote before starting")),
		mcp.WithString("approvalMode", mcp.Description("agent_review or notify; legacy auto normalized to agent_review")),
		mcp.WithString("reason", mcp.Description("Updated reason")),
		mcp.WithString("regime", mcp.Description("Comma-separated satisfying regimes")),
		mcp.WithString("conditions_json", mcp.Description("JSON object of replacement watch conditions")),
		mcp.WithNumber("minAtr", mcp.Description("Minimum ATR")),
		mcp.WithNumber("maxAtr", mcp.Description("Maximum ATR")),
		mcp.WithNumber("minAbsTrendPct", mcp.Description("Minimum absolute trend %")),
		mcp.WithNumber("maxAbsTrendPct", mcp.Description("Maximum absolute trend %")),
		mcp.WithNumber("minVolatility", mcp.Description("Minimum realized volatility")),
		mcp.WithNumber("maxVolatility", mcp.Description("Maximum realized volatility")),
		mcp.WithNumber("minVolPercentile", mcp.Description("Minimum volatility percentile (0..1)")),
		mcp.WithNumber("maxVolPercentile", mcp.Description("Maximum volatility percentile (0..1)")),
		mcp.WithNumber("minRangePct", mcp.Description("Minimum range %")),
		mcp.WithNumber("maxRangePct", mcp.Description("Maximum range %")),
		mcp.WithNumber("confirmChecks", mcp.Description("Consecutive matching checks required")),
		mcp.WithNumber("expiresInHours", mcp.Description("New expiry in hours from now")),
		mcp.WithNumber("priceRange", mcp.Description("Grid width")),
		mcp.WithNumber("gridSize", mcp.Description("Grid steps")),
		mcp.WithNumber("tradeAmount", mcp.Description("Base qty per grid order")),
		mcp.WithNumber("maxLoss", mcp.Description("Grid protection max loss (USDT)")),
		mcp.WithNumber("maxLossPct", mcp.Description("Grid protection max loss %")),
		mcp.WithNumber("maxShifts", mcp.Description("Grid protection max shifts")),
		mcp.WithNumber("pauseDuration", mcp.Description("Grid protection pause duration (s)")),
		mcp.WithNumber("priceChangeThreshold", mcp.Description("Grid protection resume move")),
		mcp.WithNumber("shiftThresholdMultiplier", mcp.Description("Grid recenter multiplier")),
		mcp.WithNumber("minShiftInterval", mcp.Description("Grid min seconds between shifts")),
		mcp.WithNumber("fastTicks", mcp.Description("Momentum fast ticks")),
		mcp.WithNumber("slowTicks", mcp.Description("Momentum slow ticks")),
		mcp.WithNumber("tradeQuote", mcp.Description("Momentum quote per entry")),
		mcp.WithNumber("thresholdPct", mcp.Description("Momentum crossover buffer %")),
		mcp.WithNumber("buyQuote", mcp.Description("DCA quote per buy")),
		mcp.WithNumber("dropStepPct", mcp.Description("DCA drop step %")),
		mcp.WithNumber("takeProfitPct", mcp.Description("DCA take profit %")),
		mcp.WithBoolean("buyOnInit", mcp.Description("DCA buy on start")),
		mcp.WithNumber("lookback", mcp.Description("Guarded grid lookback ticks")),
		mcp.WithNumber("maxTrendPct", mcp.Description("Guarded grid max trend %")),
		mcp.WithNumber("maxVolPct", mcp.Description("Guarded grid max vol %")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		args := req.GetArguments()
		patch := map[string]any{}
		params, err := watchParamsFromRequest(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if len(params) > 0 {
			patch["params"] = params
		}
		if _, ok := args["budgetQuote"]; ok {
			if v, ok := argFloat(args["budgetQuote"]); ok {
				patch["budgetQuote"] = v
			}
		}
		if _, ok := args["budgetBase"]; ok {
			if v, ok := argFloat(args["budgetBase"]); ok {
				patch["budgetBase"] = v
			}
		}
		if v, ok := argBool(args["autoBuyBase"]); ok {
			patch["autoBuyBase"] = v
		}
		if _, ok := args["approvalMode"]; ok {
			patch["approvalMode"] = req.GetString("approvalMode", "")
		}
		if _, ok := args["reason"]; ok {
			patch["reason"] = req.GetString("reason", "")
		}
		cond, present, err := watchConditionsFromRequest(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if present {
			patch["conditions"] = cond
		}
		if hours := req.GetFloat("expiresInHours", 0); hours > 0 {
			patch["expiresAt"] = time.Now().UTC().Add(time.Duration(hours * float64(time.Hour))).Format(time.RFC3339)
		}
		res, err := client.UpdateWatchPlan(ctx, id, patch)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("cancel_watch_plan",
		mcp.WithDescription("Cancel/dismiss a watch plan tile. Waiting/ready plans are cancelled; started plans are dismissed without stopping a running bot; plans with a dead bot are marked ended."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Watch plan id")),
		mcp.WithString("reason", mcp.Description("Why the plan is cancelled")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		res, err := client.CancelWatchPlan(ctx, id, req.GetString("reason", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("start_watch_plan",
		mcp.WithDescription("Explicitly start a bot from a watch plan after review (the watcher never starts bots). Uses the plan's strategy/params/budgets and current or given price."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Watch plan id")),
		mcp.WithNumber("price", mcp.Description("Optional start/grid center price (default: latest snapshot or market price)")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		res, err := client.StartWatchPlan(ctx, id, req.GetFloat("price", 0))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("get_agent_review_status",
		mcp.WithDescription("Get periodic agent review scheduler status: interval, next/last review, review count today, pending ready plans and recent review history."),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.AgentReviewStatus(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("set_agent_review_settings",
		mcp.WithDescription("Update periodic agent review settings. Reviews are rare by default: interval 900s (15m), minimum 300s (5m); maxPerDay defaults to 96."),
		mcp.WithBoolean("enabled", mcp.Description("Enable or disable scheduled/event reviews (manual Review now still works)")),
		mcp.WithNumber("intervalSeconds", mcp.Description("Minimum seconds between reviews (300..21600, default 900)")),
		mcp.WithNumber("maxPerDay", mcp.Description("Maximum scheduled/event reviews per UTC day")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		settings := map[string]any{"enabled": true, "intervalSeconds": 900.0, "maxPerDay": 96.0}
		if st, err := client.AgentReviewStatus(ctx); err == nil {
			if cur, ok := st["settings"].(map[string]any); ok {
				for k, v := range cur {
					settings[k] = v
				}
			}
		}
		args := req.GetArguments()
		if v, ok := argBool(args["enabled"]); ok {
			settings["enabled"] = v
		}
		if _, ok := args["intervalSeconds"]; ok {
			settings["intervalSeconds"] = req.GetInt("intervalSeconds", 900)
		}
		if _, ok := args["maxPerDay"]; ok {
			settings["maxPerDay"] = req.GetInt("maxPerDay", 96)
		}
		res, err := client.SetAgentReviewSettings(ctx, settings)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("run_agent_review",
		mcp.WithDescription("Request an immediate manual agent review (the 'Review now' action). Runs asynchronously and respects single-flight; use sparingly."),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.RunAgentReviewNow(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("stop_agent_analysis",
		mcp.WithDescription("Stop the active agent analysis/review run (automatic scheduled review or manual chat prompt) in the shared session."),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.StopAgentAnalysis(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("get_bot_ticks",
		mcp.WithDescription("Get recent tick debug records for a bot (price, time, strategy telemetry such as SMAs/guard/DCA state)."),
		mcp.WithString("id", mcp.Required(), mcp.Description("Bot id or run id")),
		mcp.WithNumber("limit", mcp.Description("Max records (default 50)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		res, err := client.BotTicks(ctx, id, req.GetInt("limit", 50))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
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
		mcp.WithDescription("Get filled trades with filters by run/bot/symbol/side/time and pagination."),
		mcp.WithString("bot", mcp.Description("Bot id (optional)")),
		mcp.WithString("run_id", mcp.Description("Immutable run id (optional)")),
		mcp.WithString("symbol", mcp.Description("Trading symbol, e.g. ETHUSDT")),
		mcp.WithString("side", mcp.Description("BUY or SELL")),
		mcp.WithString("from", mcp.Description("Start time (RFC3339)")),
		mcp.WithString("to", mcp.Description("End time (RFC3339)")),
		mcp.WithNumber("limit", mcp.Description("Max entries (default 50)")),
		mcp.WithNumber("offset", mcp.Description("Offset for pagination")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		params := map[string]string{
			"bot":    req.GetString("bot", ""),
			"run_id": req.GetString("run_id", ""),
			"symbol": req.GetString("symbol", ""),
			"side":   req.GetString("side", ""),
			"from":   req.GetString("from", ""),
			"to":     req.GetString("to", ""),
			"limit":  fmt.Sprintf("%d", req.GetInt("limit", 50)),
			"offset": fmt.Sprintf("%d", req.GetInt("offset", 0)),
		}
		r, err := client.TradesFiltered(ctx, params)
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

	add(mcp.NewTool("backtest_strategy",
		mcp.WithDescription("Isolated full-strategy backtest over recent candles or a synthetic market regime. Supports grid, grid_guarded, dca, momentum with all strategy params, fees and initial capital."),
		mcp.WithString("symbol", mcp.Required(), mcp.Description("Trading pair")),
		mcp.WithString("strategy", mcp.Required(), mcp.Description("Strategy: grid, grid_guarded, dca, momentum")),
		mcp.WithString("interval", mcp.Description("Kline interval (default 1h)")),
		mcp.WithNumber("limit", mcp.Description("Number of candles (default 200)")),
		mcp.WithString("regime", mcp.Description("Synthetic market regime: range, low_vol, high_vol, trend_up, trend_down (optional)")),
		mcp.WithNumber("fee", mcp.Description("Fee per side (default 0.001)")),
		mcp.WithNumber("budgetQuote", mcp.Description("Initial quote capital (default 10000)")),
		mcp.WithNumber("budgetBase", mcp.Description("Initial base capital (default half of quote/price)")),
		mcp.WithNumber("priceRange", mcp.Description("Grid: width")),
		mcp.WithNumber("gridSize", mcp.Description("Grid: steps")),
		mcp.WithNumber("tradeAmount", mcp.Description("Grid: base qty per order")),
		mcp.WithNumber("maxLoss", mcp.Description("Grid protection: max loss USDT")),
		mcp.WithNumber("maxLossPct", mcp.Description("Grid protection: max loss %")),
		mcp.WithNumber("maxShifts", mcp.Description("Grid protection: max shifts")),
		mcp.WithNumber("pauseDuration", mcp.Description("Grid protection: pause seconds")),
		mcp.WithNumber("priceChangeThreshold", mcp.Description("Grid protection: resume move")),
		mcp.WithNumber("shiftThresholdMultiplier", mcp.Description("Grid protection: recenter multiplier")),
		mcp.WithNumber("minShiftInterval", mcp.Description("Grid protection: cooldown seconds")),
		mcp.WithNumber("fastTicks", mcp.Description("Momentum: fast SMA ticks")),
		mcp.WithNumber("slowTicks", mcp.Description("Momentum: slow SMA ticks")),
		mcp.WithNumber("tradeQuote", mcp.Description("Momentum: quote per entry")),
		mcp.WithNumber("thresholdPct", mcp.Description("Momentum: crossover buffer %")),
		mcp.WithNumber("buyQuote", mcp.Description("DCA: quote per buy")),
		mcp.WithNumber("dropStepPct", mcp.Description("DCA: buy drop %")),
		mcp.WithNumber("takeProfitPct", mcp.Description("DCA: take profit %")),
		mcp.WithBoolean("buyOnInit", mcp.Description("DCA: buy immediately")),
		mcp.WithNumber("lookback", mcp.Description("Guarded grid: guard lookback")),
		mcp.WithNumber("maxTrendPct", mcp.Description("Guarded grid: max trend %")),
		mcp.WithNumber("maxVolPct", mcp.Description("Guarded grid: max volatility %")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		symbol, err := req.RequireString("symbol")
		if err != nil {
			return mcp.NewToolResultError("symbol is required"), nil
		}
		strategyName, err := req.RequireString("strategy")
		if err != nil {
			return mcp.NewToolResultError("strategy is required"), nil
		}
		res, err := client.Backtest(ctx, mcpbridge.BacktestParams{
			Symbol: symbol, Strategy: strategyName, Params: strategyParamsFromRequest(req),
			Interval: req.GetString("interval", "1h"), Limit: req.GetInt("limit", 200),
			Regime: req.GetString("regime", ""), Fee: req.GetFloat("fee", 0.001),
			BudgetQuote: req.GetFloat("budgetQuote", 0), BudgetBase: req.GetFloat("budgetBase", 0),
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
		mcp.WithNumber("fastTicks", mcp.Description("Momentum: fast SMA window in ticks")),
		mcp.WithNumber("slowTicks", mcp.Description("Momentum: slow SMA window in ticks")),
		mcp.WithNumber("tradeQuote", mcp.Description("Momentum: quote amount per entry")),
		mcp.WithNumber("thresholdPct", mcp.Description("Momentum: crossover buffer %")),
		mcp.WithNumber("buyQuote", mcp.Description("DCA: quote spent per buy")),
		mcp.WithNumber("dropStepPct", mcp.Description("DCA: drop % from last fill before next buy")),
		mcp.WithNumber("takeProfitPct", mcp.Description("DCA: take-profit % above average entry")),
		mcp.WithBoolean("buyOnInit", mcp.Description("DCA: place first buy immediately")),
		mcp.WithNumber("lookback", mcp.Description("Guarded grid: ticks used for trend/volatility guard")),
		mcp.WithNumber("maxTrendPct", mcp.Description("Guarded grid: pause above trend % over lookback")),
		mcp.WithNumber("maxVolPct", mcp.Description("Guarded grid: pause above per-tick volatility %")),
		mcp.WithNumber("startPrice", mcp.Description("Grid center price (default: current)")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("id is required"), nil
		}
		params := strategyParamsFromRequest(req)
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

	add(mcp.NewTool("get_portfolio_stats",
		mcp.WithDescription("Get account-level portfolio statistics in USDT: current value, starting baseline, total/period PnL, peak/drawdown, history points and trading summary."),
		mcp.WithString("period", mcp.Description("Period: 24h, 7d, 30d or all (default all = since baseline)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := client.PortfolioStats(ctx, req.GetString("period", "all"))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
	})

	add(mcp.NewTool("set_portfolio_baseline",
		mcp.WithDescription("Set the persisted portfolio starting value in USDT (manual) or rebase it to the current portfolio value. Audit-logged; affects 'since start' statistics only."),
		mcp.WithNumber("equity", mcp.Description("Manual starting value in USDT (ignored when rebase=true)")),
		mcp.WithString("startedAt", mcp.Description("Optional baseline start time (RFC3339, default now)")),
		mcp.WithString("note", mcp.Description("Optional note explaining the baseline")),
		mcp.WithBoolean("rebase", mcp.Description("Use the current portfolio value as the new starting value")),
		mcp.WithNumber("decision_id", mcp.Description("Decision id from report_decision (for tracing)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rebase, _ := argBool(req.GetArguments()["rebase"])
		res, err := client.SetPortfolioBaseline(ctx, req.GetFloat("equity", 0), req.GetString("startedAt", ""), req.GetString("note", ""), rebase)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(res)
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
