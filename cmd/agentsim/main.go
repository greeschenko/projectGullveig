package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"greeschenko/projectGullveig/internal/config"
	"greeschenko/projectGullveig/internal/mcpbridge"
	"greeschenko/projectGullveig/internal/mcpserver"
)

type simAgent struct {
	ic         *mcpclient.Client
	httpBase   string
	decisions  *os.File
	samples    *os.File
	symbol     string
	gridSize   int
	tradeAmt   float64
	budgetQ    float64
	budgetB    float64
	feeRate    float64
	lastCenter float64
	reviewInt  time.Duration
	sampleInt  time.Duration
	started    time.Time
}

func (a *simAgent) call(ctx context.Context, name string, args map[string]any) (string, error) {
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := a.ic.CallTool(ctx, req)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if res.IsError {
		return b.String(), fmt.Errorf("tool error: %s", strings.TrimSpace(b.String()))
	}
	return b.String(), nil
}

func (a *simAgent) logDecision(action, summary, rationale string) int64 {
	ts := time.Now().UTC().Format(time.RFC3339)
	fmt.Fprintf(a.decisions, "%s | %s | %s | %s\n", ts, action, summary, rationale)
	_ = a.decisions.Sync()
	// Publish via MCP report_decision (what a real agent would call).
	text, err := a.call(context.Background(), "report_decision", map[string]any{
		"summary": summary, "rationale": rationale, "action": action,
	})
	if err != nil {
		fmt.Println("report_decision err:", err)
		return 0
	}
	var out struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal([]byte(text), &out)
	return out.ID
}

func (a *simAgent) httpJSON(path string) (map[string]any, error) {
	resp, err := http.Get(a.httpBase + path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

type botInfo struct {
	ID      string `json:"id"`
	Symbol  string `json:"symbol"`
	Running bool   `json:"running"`
}
type statsResp struct {
	LastPrice  float64 `json:"lastPrice"`
	ATR        float64 `json:"atr"`
	TrendPct   float64 `json:"trendPct"`
	Volatility float64 `json:"volatility"`
}
type suggestResp struct {
	Step          float64 `json:"step"`
	PriceRange    float64 `json:"priceRange"`
	BreakEvenStep float64 `json:"breakEvenStep"`
	Viable        bool    `json:"viable"`
}
type forecastResp struct {
	Regime              string  `json:"regime"`
	GridViable          bool    `json:"gridViable"`
	SuggestedStep       float64 `json:"suggestedStep"`
	SuggestedPriceRange float64 `json:"suggestedPriceRange"`
	Direction           string  `json:"direction"`
	TrendZ              float64 `json:"trendZ"`
	VolForecastPct      float64 `json:"volForecastPct"`
	Reason              string  `json:"reason"`
}
type newsResp struct {
	Score       float64 `json:"score"`
	MarketScore float64 `json:"marketScore"`
	Label       string  `json:"label"`
	Relevant    int     `json:"relevant"`
	Articles    int     `json:"articles"`
	Bullish     int     `json:"bullish"`
	Bearish     int     `json:"bearish"`
}

func (a *simAgent) review(ctx context.Context) {
	// 1) market stats via MCP
	stText, err := a.call(ctx, "get_market_stats", map[string]any{
		"symbol": a.symbol, "interval": "1h", "limit": 200,
	})
	if err != nil {
		fmt.Println("review stats err:", err)
		return
	}
	var st statsResp
	_ = json.Unmarshal([]byte(stText), &st)

	// 2) suggest_grid via MCP
	sgText, err := a.call(ctx, "suggest_grid", map[string]any{
		"symbol": a.symbol, "interval": "1h", "gridSize": float64(a.gridSize), "feeRate": a.feeRate,
	})
	if err != nil {
		fmt.Println("review suggest err:", err)
		return
	}
	var sg suggestResp
	_ = json.Unmarshal([]byte(sgText), &sg)

	// 2b) causal market forecast via MCP (optional if unavailable)
	var fc forecastResp
	fcAvailable := false
	if fcText, fcErr := a.call(ctx, "get_market_forecast", map[string]any{
		"symbol": a.symbol, "interval": "1h", "limit": 200, "feeRate": a.feeRate, "gridSize": float64(a.gridSize),
	}); fcErr != nil {
		fmt.Println("review forecast err:", fcErr)
	} else if json.Unmarshal([]byte(fcText), &fc) == nil {
		fcAvailable = true
	}

	// 2c) public RSS news sentiment via MCP (optional if unavailable)
	var ns newsResp
	newsAvailable := false
	if nText, nErr := a.call(ctx, "get_news_sentiment", map[string]any{
		"symbol": a.symbol, "windowHours": 24,
	}); nErr != nil {
		fmt.Println("review news err:", nErr)
	} else if json.Unmarshal([]byte(nText), &ns) == nil {
		newsAvailable = true
	}

	// 3) list bots via MCP
	bText, err := a.call(ctx, "list_bots", nil)
	if err != nil {
		fmt.Println("review list err:", err)
		return
	}
	var br []botInfo
	_ = json.Unmarshal([]byte(bText), &br)

	running := 0
	for _, b := range br {
		if b.Running && b.Symbol == a.symbol {
			running++
		}
	}

	// 4) decide: combine fee/ATR grid viability, causal forecast regime and news risk-off.
	viable := sg.Viable
	var blockers []string
	if fcAvailable && !fc.GridViable {
		viable = false
		blockers = append(blockers, fmt.Sprintf("forecast=%s (%s)", fc.Regime, fc.Reason))
	}
	riskOff := newsAvailable && ns.Relevant > 0 && ns.Score <= -0.35
	if riskOff {
		viable = false
		blockers = append(blockers, fmt.Sprintf("news risk-off score=%.2f (%s, relevant=%d)", ns.Score, ns.Label, ns.Relevant))
	}
	if !viable {
		why := strings.Join(blockers, "; ")
		if why == "" {
			why = fmt.Sprintf("atr=%.2f < breakEven*1.05 (be=%.2f)", st.ATR, sg.BreakEvenStep)
		}
		if running > 0 {
			decisionID := a.logDecision("stop_bot", "Stop bot: grid not viable", why)
			for _, b := range br {
				if b.Running && b.Symbol == a.symbol {
					_, _ = a.call(ctx, "stop_bot", map[string]any{"id": b.ID, "decision_id": decisionID})
				}
			}
		} else {
			a.logDecision("hold", "Stay flat: grid not viable", why)
		}
		return
	}

	moved := a.lastCenter == 0 || math.Abs(st.LastPrice-a.lastCenter)/a.lastCenter >= 0.004
	if running == 0 || moved {
		reason := "no bot running"
		if moved && running > 0 {
			reason = fmt.Sprintf("price moved %.2f%% from center %.2f -> re-center", (st.LastPrice-a.lastCenter)/a.lastCenter*100, a.lastCenter)
		}
		if fcAvailable {
			reason += fmt.Sprintf("; forecast=%s dir=%s trendZ=%+.2f vol=%.2f%%", fc.Regime, fc.Direction, fc.TrendZ, fc.VolForecastPct)
		}
		if newsAvailable {
			reason += fmt.Sprintf("; news=%+.2f %s (market=%+.2f, relevant=%d/%d)", ns.Score, ns.Label, ns.MarketScore, ns.Relevant, ns.Articles)
		}
		priceRange := sg.PriceRange
		if fcAvailable && fc.SuggestedPriceRange > 0 {
			priceRange = fc.SuggestedPriceRange
		}
		decisionID := a.logDecision("recenter_or_start", "Start/re-center grid",
			fmt.Sprintf("price=%.2f atr=%.2f step=%.2f viable=%v (%s)", st.LastPrice, st.ATR, sg.Step, viable, reason))
		for _, b := range br {
			if b.Running && b.Symbol == a.symbol {
				_, _ = a.call(ctx, "stop_bot", map[string]any{"id": b.ID, "decision_id": decisionID})
			}
		}
		startText, err := a.call(ctx, "start_bot", map[string]any{
			"symbol": a.symbol, "strategy": "grid",
			"budgetQuote": a.budgetQ, "budgetBase": a.budgetB,
			"startPrice": st.LastPrice, "intervalSeconds": 15,
			"priceRange": priceRange, "gridSize": float64(a.gridSize), "tradeAmount": a.tradeAmt,
			"decision_id": decisionID,
		})
		fmt.Printf("[review] start_bot -> %s\n", strings.TrimSpace(startText))
		if err == nil {
			a.lastCenter = st.LastPrice
		}
	}
}

func (a *simAgent) sample(ctx context.Context) {
	ts := time.Now().UTC().Format(time.RFC3339)
	port, _ := a.httpJSON("/portfolio")
	rec, _ := a.httpJSON("/reconcile")
	bots, _ := a.httpJSON("/bots")
	stats, _ := a.httpJSON("/market/stats?symbol=" + a.symbol + "&interval=1m&limit=1")

	nw := num(port["totalNetWorth"])
	real := num(port["realized"])
	unreal := num(port["unrealized"])
	qd := math.Abs(num(rec["quoteActual"]) - num(rec["quoteExpected"]))
	bd := math.Abs(num(rec["baseActual"]) - num(rec["baseExpected"]))
	nb := 0
	ticks := 0
	if b, ok := bots["bots"].([]any); ok {
		nb = len(b)
		for _, x := range b {
			if m, ok := x.(map[string]any); ok {
				ticks += int(num(m["ticks"]))
			}
		}
	}
	price := 0.0
	if stats != nil {
		price = num(stats["lastPrice"])
	}
	fmt.Fprintf(a.samples, "%s,%.4f,%.4f,%.4f,%.4f,%.6f,%.6f,%d,%d\n",
		ts, price, nw, real, unreal, qd, bd, nb, ticks)
	_ = a.samples.Sync()
}

func num(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func main() {
	daemon := flag.String("daemon", config.DefaultDaemonURL, "daemon URL")
	duration := flag.Duration("duration", 3*time.Hour, "total run duration")
	reviewInt := flag.Duration("review", 30*time.Minute, "agent review interval")
	sampleInt := flag.Duration("sample", 2*time.Minute, "sampling interval")
	symbol := flag.String("symbol", "ETHUSDT", "symbol")
	gridSize := flag.Int("grid", 20, "grid steps")
	amount := flag.Float64("amount", 0.01, "trade amount")
	bq := flag.Float64("bq", 300, "budget quote")
	bb := flag.Float64("bb", 0.15, "budget base")
	fee := flag.Float64("fee", 0.001, "fee rate for suggest_grid")
	outDir := flag.String("out", "/tmp/opencode/agentsim", "output dir")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0755); err != nil {
		fmt.Println("mkdir:", err)
		os.Exit(1)
	}
	decisions, _ := os.Create(filepath.Join(*outDir, "decisions.log"))
	samples, _ := os.Create(filepath.Join(*outDir, "samples.csv"))
	fmt.Fprintln(samples, "time,price,netWorth,realized,unrealized,quoteDrift,baseDrift,bots,ticks")

	ctx := context.Background()
	cl := mcpbridge.New(*daemon)
	srv := mcpserver.NewWithOptions(cl, mcpserver.Options{
		Agent: "agentsim", Session: fmt.Sprintf("agentsim-%d", time.Now().Unix()),
	})
	ic, err := mcpclient.NewInProcessClient(srv)
	if err != nil {
		fmt.Println("mcp client:", err)
		os.Exit(1)
	}
	if err := ic.Start(ctx); err != nil {
		fmt.Println("mcp start:", err)
		os.Exit(1)
	}
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "agentsim", Version: "1.0.0"}
	if _, err := ic.Initialize(ctx, init); err != nil {
		fmt.Println("mcp init:", err)
		os.Exit(1)
	}
	defer ic.Close()

	a := &simAgent{
		ic: ic, httpBase: *daemon, decisions: decisions, samples: samples,
		symbol: *symbol, gridSize: *gridSize, tradeAmt: *amount,
		budgetQ: *bq, budgetB: *bb, feeRate: *fee,
		reviewInt: *reviewInt, sampleInt: *sampleInt, started: time.Now(),
	}

	fmt.Printf("agentsim start: symbol=%s duration=%s review=%s sample=%s\n", a.symbol, *duration, *reviewInt, *sampleInt)
	a.review(ctx)
	lastReview := time.Now()
	lastSample := time.Now()
	deadline := a.started.Add(*duration)

	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			goto finish
		case <-tick.C:
			now := time.Now()
			if now.Sub(lastReview) >= a.reviewInt {
				a.review(ctx)
				lastReview = now
			}
			if now.Sub(lastSample) >= a.sampleInt {
				a.sample(ctx)
				lastSample = now
			}
		}
	}

finish:
	decisionID := a.logDecision("emergency_stop", "Experiment complete", fmt.Sprintf("duration=%s", *duration))
	stopText, err := a.call(ctx, "emergency_stop", map[string]any{"decision_id": decisionID})
	if err != nil {
		fmt.Println("emergency_stop err:", err)
	} else {
		fmt.Println("emergency_stop ->", strings.TrimSpace(stopText))
	}
	_ = decisions.Sync()
	_ = decisions.Close()
	_ = samples.Sync()
	_ = samples.Close()
	fmt.Println("AGENTSIM DONE")
}
