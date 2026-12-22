package web

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/market"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/utils"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Server serves the dashboard and the WebSocket event stream.
type Server struct {
	mgr  *manager.Manager
	hub  *Hub
	tmpl *template.Template

	equity        EquityFunc
	stats         StatsFunc
	backtestFn    BacktestFunc
	settingsSaver func(manager.RiskLimits) error
	symbols       []string
	gridDefaults  strategy.GridProtection
	mode          string
	authEnabled   bool
	listenAddr    string

	audit           AuditFunc
	trades          TradesFunc
	decisions       DecisionsFunc
	equityTotals    EquityTotalsFunc
	logs            LogFunc
	forecastFn      ForecastFunc
	newsFn          NewsFunc
	reconcileStatus ReconcileStatusFunc
	alerts          AlertsFunc
	forward         ForwardFunc
	agentActions    AgentActionsFunc
	botArchive      BotArchiveFunc
}

// EquityFunc returns a bot's equity history.
type EquityFunc func(botID string, limit int) (any, error)

// StatsFunc returns market analytics for a symbol.
type StatsFunc func(ctx context.Context, symbol string) (market.Stats, error)

// BacktestParams describes a backtest run.
type BacktestParams struct {
	Symbol      string
	Strategy    string
	Params      map[string]any
	Interval    string
	Limit       int
	Regime      string
	BudgetQuote float64
	BudgetBase  float64
	PriceRange  float64
	GridSize    int
	TradeAmount float64
	Fee         float64
	Protection  strategy.GridProtection
}

// BacktestFunc runs an isolated strategy backtest.
type BacktestFunc func(ctx context.Context, p BacktestParams) (backtest.StrategySimResult, error)

// SetEquity attaches an equity-history source (bot detail chart).
func (s *Server) SetEquity(f EquityFunc) { s.equity = f }

// SetStats attaches a market-stats source (markets page).
func (s *Server) SetStats(f StatsFunc) { s.stats = f }

// SetBacktest attaches a backtest source (backtest page).
func (s *Server) SetBacktest(f BacktestFunc) { s.backtestFn = f }

// SetSettingsSaver attaches a hook to persist risk-limit changes.
func (s *Server) SetSettingsSaver(f func(manager.RiskLimits) error) { s.settingsSaver = f }

// SetSymbols sets the tradable symbol whitelist shown on the markets page and
// enforced by the manager.
func (s *Server) SetSymbols(syms []string) {
	s.symbols = syms
	if s.mgr != nil {
		s.mgr.SetSymbols(syms)
	}
}

func New(mgr *manager.Manager, bus *events.Bus) *Server {
	s := &Server{
		mgr:          mgr,
		hub:          NewHub(bus),
		gridDefaults: strategy.DefaultGridProtection(),
	}
	s.tmpl = template.Must(template.New("").Funcs(template.FuncMap{
		"navBadges": s.navBadges,
	}).ParseFS(templatesFS, "templates/*.html"))
	return s
}

// SetGridDefaults sets the grid protection defaults shown in the start wizard.
func (s *Server) SetGridDefaults(p strategy.GridProtection) { s.gridDefaults = p }

// SetMode records the trading mode shown as a badge in the navigation.
func (s *Server) SetMode(mode string) { s.mode = mode }

// SetAuthEnabled records whether token/cookie auth is active.
func (s *Server) SetAuthEnabled(enabled bool) { s.authEnabled = enabled }

// SetListenAddr records the HTTP listen address for the exposure warning.
func (s *Server) SetListenAddr(addr string) { s.listenAddr = addr }

func isLoopbackAddr(addr string) bool {
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) navBadges() template.HTML {
	var parts []string
	mode := strings.ToLower(strings.TrimSpace(s.mode))
	label, cls, title := "MODE n/a", "mode-neutral", "Trading mode is not reported by this server"
	switch mode {
	case "live":
		label, cls, title = "LIVE", "mode-live", "LIVE trading with real funds"
	case "testnet":
		label, cls, title = "TESTNET", "mode-testnet", "Trading on Binance Spot Testnet with virtual funds"
	case "paper":
		label, cls, title = "PAPER", "mode-paper", "Paper/simulated trading"
	default:
		if mode != "" {
			label = strings.ToUpper(mode)
		}
	}
	parts = append(parts, `<span class="mode-badge `+cls+`" title="`+template.HTMLEscapeString(title)+`">`+template.HTMLEscapeString(label)+`</span>`)
	if s.authEnabled {
		parts = append(parts, `<span class="mode-badge auth-on" title="UI and API are protected by -token authentication">TOKEN AUTH</span>`)
	} else {
		parts = append(parts, `<span class="mode-badge auth-off" title="No -token set: anyone who can reach this address can use the UI/API/MCP">NO TOKEN</span>`)
	}
	if s.listenAddr != "" && !isLoopbackAddr(s.listenAddr) {
		if s.authEnabled {
			parts = append(parts, `<span class="mode-badge listen-on" title="Listening on `+template.HTMLEscapeString(s.listenAddr)+` (reachable from the local network)">LAN</span>`)
		} else {
			parts = append(parts, `<span class="mode-badge listen-warn" title="Listening on `+template.HTMLEscapeString(s.listenAddr)+` without a token: exposed to the local network">LAN OPEN</span>`)
		}
	}
	return template.HTML(strings.Join(parts, " "))
}

type gridDefaultsView struct {
	MaxLoss                  float64
	MaxLossPct               float64
	MaxShifts                int
	PauseDurationMin         float64
	PriceChangeThresholdPct  float64
	ShiftThresholdMultiplier float64
	MinShiftIntervalSec      float64
}

func (s *Server) gridDefaultsView() gridDefaultsView {
	p := s.gridDefaults
	return gridDefaultsView{
		MaxLoss:                  p.MaxLoss,
		MaxLossPct:               p.MaxLossPct,
		MaxShifts:                p.MaxShifts,
		PauseDurationMin:         p.PauseDuration.Minutes(),
		PriceChangeThresholdPct:  p.PriceChangeThreshold * 100,
		ShiftThresholdMultiplier: p.ShiftThresholdMultiplier,
		MinShiftIntervalSec:      p.MinShiftInterval.Seconds(),
	}
}

// Hub exposes the WebSocket hub (for lifecycle/shutdown).
func (s *Server) Hub() *Hub { return s.hub }

// Register adds dashboard, UI fragments and WebSocket routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", s.handleDashboard)
	mux.HandleFunc("GET /ws", s.hub.ServeWS)
	if sub, err := fs.Sub(staticFS, "static"); err == nil {
		mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(sub))))
	}
	mux.HandleFunc("GET /ui/overview", s.handleUIOverview)
	mux.HandleFunc("GET /ui/bots", s.handleUIBots)
	mux.HandleFunc("POST /ui/bots", s.handleUIStart)
	mux.HandleFunc("DELETE /ui/bots/{id}", s.handleUIStop)
	mux.HandleFunc("POST /ui/emergency-stop", s.handleUIEmergencyStop)
	mux.HandleFunc("POST /ui/resume", s.handleUIResume)
	mux.HandleFunc("GET /markets", s.handleMarkets)
	mux.HandleFunc("GET /backtest", s.handleBacktestPage)
	mux.HandleFunc("POST /ui/backtest", s.handleUIBacktest)
	mux.HandleFunc("GET /settings", s.handleSettings)
	mux.HandleFunc("POST /ui/settings", s.handleUISettings)
	mux.HandleFunc("GET /ui/bots/{id}", s.handleBotDetail)
	mux.HandleFunc("GET /ui/bots/{id}/live", s.handleBotDetailLive)
	mux.HandleFunc("GET /ui/status", s.handleUIStatus)
	mux.HandleFunc("GET /obs/audit", s.handleAuditPage)
	mux.HandleFunc("GET /obs/trades", s.handleTradesPage)
	mux.HandleFunc("GET /obs/decisions", s.handleDecisionsPage)
	mux.HandleFunc("GET /obs/history", s.handleHistoryPage)
	mux.HandleFunc("GET /obs/forecast", s.handleForecastPage)
	mux.HandleFunc("GET /obs/logs", s.handleLogsPage)
	mux.HandleFunc("GET /obs/alerts", s.handleAlertsPage)
	mux.HandleFunc("GET /obs/agent", s.handleAgentPage)
}

type botRow struct {
	ID            string
	Symbol        string
	Strategy      string
	StrategyTitle string
	StrategyText  string
	StatusText    string
	Running       bool
	BudgetQuote   float64
	BudgetBase    float64
	Realized      float64
	Unrealized    float64
	NetWorth      float64
	PnL           float64
	ReturnPct     float64
	Fees          float64
	Trades        int
	Ticks         int64
	OpenOrders    int
	LastError     string
}

func strategyPresentation(name string) (title, description string) {
	switch name {
	case "grid":
		return "Grid", "Buys lower and sells higher inside a chosen price range."
	case "grid_guarded":
		return "Guarded grid", "A grid that pauses when the market trends too hard or becomes too volatile."
	case "dca":
		return "DCA + take-profit", "Buys in chunks on dips and sells once the target profit above average entry is reached."
	case "momentum":
		return "Trend following", "Buys when the short-term trend turns up and moves to cash when it turns down."
	default:
		if name == "" {
			return "Bot", ""
		}
		return name, "Custom strategy."
	}
}

type pairOptionView struct {
	Symbol string
	Base   string
}

func (s *Server) pairOptions() []pairOptionView {
	syms := s.symbols
	if len(syms) == 0 {
		syms = []string{"ETHUSDT"}
	}
	seen := map[string]bool{}
	out := make([]pairOptionView, 0, len(syms))
	for _, sym := range syms {
		sym = strings.ToUpper(strings.TrimSpace(sym))
		if sym == "" || seen[sym] {
			continue
		}
		seen[sym] = true
		base, _ := utils.ParsePair(sym)
		out = append(out, pairOptionView{Symbol: sym, Base: base})
	}
	if len(out) == 0 {
		out = append(out, pairOptionView{Symbol: "ETHUSDT", Base: "ETH"})
	}
	return out
}

type dashboardData struct {
	Bots           []botRow
	Pairs          []pairOptionView
	Halted         bool
	Halt           manager.HaltInfo
	RunningBots    int
	ReservedQuote  float64
	AvailableQuote float64
	NetWorth       float64
	InitialWorth   float64
	TotalPnL       float64
	ReturnPct      float64
	Realized       float64
	Unrealized     float64
	Fees           float64
	GridDefaults   gridDefaultsView
	Error          string
}

func (s *Server) buildData(errMsg string) dashboardData {
	recs := s.mgr.List()
	rows := make([]botRow, 0, len(recs))
	for _, r := range recs {
		st := r.Bot.Status()
		snap := r.Ledger.Snapshot(r.Bot.MarketPrice())
		init := r.Ledger.InitialWorth()
		pnl := snap.NetWorth - init
		ret := 0.0
		if init > 0 {
			ret = pnl / init * 100
		}
		trades := 0
		if s.trades != nil {
			if trs, err := s.trades(r.ID, 0); err == nil {
				trades = len(trs)
			}
		}
		title, desc := strategyPresentation(r.Strategy)
		rows = append(rows, botRow{
			ID: r.ID, Symbol: r.Symbol, Strategy: r.Strategy, StrategyTitle: title, StrategyText: desc,
			StatusText: r.Bot.Describe(), Running: st.Running,
			BudgetQuote: r.BudgetQuote, BudgetBase: r.BudgetBase,
			NetWorth: snap.NetWorth, Realized: snap.Realized, Unrealized: snap.Unrealized, PnL: pnl, ReturnPct: ret, Fees: snap.Fees,
			Trades: trades, Ticks: st.Ticks, OpenOrders: len(strategy.OpenOrders(r.Bot.State())), LastError: st.LastError,
		})
	}
	p := s.mgr.Portfolio()
	running := 0
	for _, r := range rows {
		if r.Running {
			running++
		}
	}
	return dashboardData{
		Bots: rows, Halted: s.mgr.Halted(), Halt: s.mgr.HaltStatus(), RunningBots: running,
		ReservedQuote: s.mgr.ReservedQuote(), AvailableQuote: s.mgr.AvailableQuote(),
		NetWorth: p.TotalNetWorth, InitialWorth: p.InitialWorth, TotalPnL: p.TotalPnL, ReturnPct: p.ReturnPct,
		Realized: p.Realized, Unrealized: p.Unrealized, Fees: p.Fees, Error: errMsg,
		GridDefaults: s.gridDefaultsView(), Pairs: s.pairOptions(),
	}
}

func (s *Server) handleUIOverview(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "overview_live", s.buildData(""))
}

func (s *Server) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "index", s.buildData(""))
}

func (s *Server) handleUIBots(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "bots", s.buildData(""))
}

func (s *Server) handleUIStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.render(w, "bots", s.buildData("invalid form"))
		return
	}
	strategy := r.FormValue("strategy")
	if strategy == "" {
		strategy = "grid"
	}
	params := map[string]any{}
	addNum := func(name string) {
		if v := parseF(r.FormValue(name)); v > 0 {
			params[name] = v
		}
	}
	switch strategy {
	case "grid":
		for _, n := range []string{"priceRange", "gridSize", "tradeAmount", "maxLoss", "maxLossPct", "maxShifts", "pauseDuration", "priceChangeThreshold", "shiftThresholdMultiplier", "minShiftInterval"} {
			addNum(n)
		}
	case "grid_guarded":
		for _, n := range []string{"priceRange", "gridSize", "tradeAmount", "maxLoss", "maxLossPct", "maxShifts", "pauseDuration", "priceChangeThreshold", "shiftThresholdMultiplier", "minShiftInterval", "lookback", "maxTrendPct", "maxVolPct"} {
			addNum(n)
		}
	case "dca":
		for _, n := range []string{"buyQuote", "dropStepPct", "takeProfitPct"} {
			addNum(n)
		}
	case "momentum":
		for _, n := range []string{"fastTicks", "slowTicks", "tradeQuote", "thresholdPct"} {
			addNum(n)
		}
	default:
		// Legacy/test strategies keep receiving grid-shaped params.
		for _, n := range []string{"priceRange", "gridSize", "tradeAmount"} {
			addNum(n)
		}
	}
	req := manager.StartRequest{
		Symbol:      r.FormValue("symbol"),
		Strategy:    strategy,
		BudgetQuote: parseF(r.FormValue("budgetQuote")),
		BudgetBase:  parseF(r.FormValue("budgetBase")),
		StartPrice:  parseF(r.FormValue("startPrice")),
		Interval:    15 * time.Second,
		Params:      params,
	}
	if req.Symbol == "" || req.Strategy == "" {
		s.render(w, "bots", s.buildData("symbol and strategy are required"))
		return
	}
	if req.StartPrice <= 0 {
		s.render(w, "bots", s.buildData("startPrice must be > 0"))
		return
	}

	if _, err := s.mgr.Start(r.Context(), req); err != nil {
		s.render(w, "bots", s.buildData(err.Error()))
		return
	}
	s.render(w, "bots", s.buildData(""))
}

func (s *Server) handleUIStop(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.Stop(r.Context(), r.PathValue("id")); err != nil {
		s.render(w, "bots", s.buildData(err.Error()))
		return
	}
	s.render(w, "bots", s.buildData(""))
}

func (s *Server) handleUIEmergencyStop(w http.ResponseWriter, r *http.Request) {
	if err := s.mgr.EmergencyStop(r.Context()); err != nil {
		s.render(w, "bots", s.buildData(err.Error()))
		return
	}
	s.render(w, "bots", s.buildData("Trading halted (kill switch engaged)."))
}

func (s *Server) handleUIResume(w http.ResponseWriter, _ *http.Request) {
	s.mgr.Resume()
	s.render(w, "bots", s.buildData("Trading resumed."))
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "template error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func parseF(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

func parseI(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return v
}

// ---- Markets ----

type marketRow struct {
	Symbol     string
	LastPrice  float64
	Volatility float64
	ATR        float64
	TrendPct   float64
	RangePct   float64
	Volume     float64
	SpreadPct  float64
}

func (s *Server) handleMarkets(w http.ResponseWriter, r *http.Request) {
	data := struct {
		Rows  []marketRow
		Error string
	}{}
	if s.stats == nil {
		data.Error = "market stats source not configured"
	} else {
		for _, sym := range s.symbols {
			st, err := s.stats(r.Context(), sym)
			if err != nil {
				data.Error = err.Error()
				continue
			}
			data.Rows = append(data.Rows, marketRow{
				Symbol:     st.Symbol,
				LastPrice:  st.LastPrice,
				Volatility: st.Volatility,
				ATR:        st.ATR,
				TrendPct:   st.TrendPct,
				RangePct:   st.RangePct,
				Volume:     st.Volume,
				SpreadPct:  st.SpreadPct,
			})
		}
	}
	s.render(w, "markets", data)
}

// ---- Backtest ----

type backtestForm struct {
	Symbol, Strategy, Regime, Interval, Limit, BudgetQuote, BudgetBase                                                    string
	PriceRange, GridSize, TradeAmount, Fee                                                                                string
	MaxLossPct, MaxLoss, MaxShifts, PauseDurationMin, PriceChangeThresholdPct, ShiftThresholdMultiplier, MinShiftInterval string
	FastTicks, SlowTicks, TradeQuote, ThresholdPct, BuyQuote, DropStepPct, TakeProfitPct, BuyOnInit                       string
	Lookback, MaxTrendPct, MaxVolPct                                                                                      string
}

type backtestData struct {
	Form      backtestForm
	HasResult bool
	Result    backtest.StrategySimResult
	Error     string
}

func (s *Server) defaultBacktestForm() backtestForm {
	p := s.gridDefaults
	return backtestForm{
		Symbol: "ETHUSDT", Strategy: "grid", Regime: "", Interval: "1h", Limit: "200",
		BudgetQuote: "10000", BudgetBase: "",
		PriceRange: "60", GridSize: "12", TradeAmount: "0.01", Fee: "0.001",
		MaxLossPct:               fmt.Sprintf("%.1f", p.MaxLossPct),
		MaxLoss:                  fmt.Sprintf("%.0f", p.MaxLoss),
		MaxShifts:                fmt.Sprintf("%d", p.MaxShifts),
		PauseDurationMin:         fmt.Sprintf("%.0f", p.PauseDuration.Minutes()),
		PriceChangeThresholdPct:  fmt.Sprintf("%.2f", p.PriceChangeThreshold*100),
		ShiftThresholdMultiplier: fmt.Sprintf("%.1f", p.ShiftThresholdMultiplier),
		MinShiftInterval:         fmt.Sprintf("%.0f", p.MinShiftInterval.Seconds()),
		FastTicks:                "5", SlowTicks: "20", TradeQuote: "100", ThresholdPct: "0",
		BuyQuote: "100", DropStepPct: "1", TakeProfitPct: "1.5", BuyOnInit: "true",
		Lookback: "20", MaxTrendPct: "2", MaxVolPct: "0.5",
	}
}

func (s *Server) handleBacktestPage(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "backtest", backtestData{Form: s.defaultBacktestForm()})
}

func (s *Server) handleUIBacktest(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	get := func(k, def string) string {
		if v := r.FormValue(k); v != "" {
			return v
		}
		return def
	}
	form := backtestForm{
		Symbol: get("symbol", "ETHUSDT"), Strategy: get("strategy", "grid"), Regime: r.FormValue("regime"),
		Interval: get("interval", "1h"), Limit: get("limit", "200"),
		BudgetQuote: r.FormValue("budgetQuote"), BudgetBase: r.FormValue("budgetBase"),
		PriceRange: r.FormValue("priceRange"), GridSize: r.FormValue("gridSize"),
		TradeAmount: r.FormValue("tradeAmount"), Fee: get("fee", "0.001"),
		MaxLossPct: r.FormValue("maxLossPct"), MaxLoss: r.FormValue("maxLoss"),
		MaxShifts: r.FormValue("maxShifts"), PauseDurationMin: r.FormValue("pauseDurationMin"),
		PriceChangeThresholdPct:  r.FormValue("priceChangeThresholdPct"),
		ShiftThresholdMultiplier: r.FormValue("shiftThresholdMultiplier"), MinShiftInterval: r.FormValue("minShiftInterval"),
		FastTicks: r.FormValue("fastTicks"), SlowTicks: r.FormValue("slowTicks"),
		TradeQuote: r.FormValue("tradeQuote"), ThresholdPct: r.FormValue("thresholdPct"),
		BuyQuote: r.FormValue("buyQuote"), DropStepPct: r.FormValue("dropStepPct"),
		TakeProfitPct: r.FormValue("takeProfitPct"), BuyOnInit: r.FormValue("buyOnInit"),
		Lookback: r.FormValue("lookback"), MaxTrendPct: r.FormValue("maxTrendPct"), MaxVolPct: r.FormValue("maxVolPct"),
	}
	data := backtestData{Form: form}
	if s.backtestFn == nil {
		data.Error = "backtest source not configured"
		s.render(w, "backtest", data)
		return
	}
	interval := form.Interval
	if interval == "" {
		interval = "1h"
	}
	limit := parseI(form.Limit)
	if limit <= 0 {
		limit = 200
	}
	params := map[string]any{}
	addNum := func(key, val string) {
		if val == "" {
			return
		}
		params[key] = parseF(val)
	}
	switch form.Strategy {
	case "grid", "grid_guarded":
		addNum("priceRange", form.PriceRange)
		addNum("gridSize", form.GridSize)
		addNum("tradeAmount", form.TradeAmount)
		addNum("maxLoss", form.MaxLoss)
		addNum("maxLossPct", form.MaxLossPct)
		addNum("maxShifts", form.MaxShifts)
		if form.PauseDurationMin != "" {
			params["pauseDuration"] = parseF(form.PauseDurationMin) * 60
		}
		if form.PriceChangeThresholdPct != "" {
			params["priceChangeThreshold"] = parseF(form.PriceChangeThresholdPct) / 100
		}
		addNum("shiftThresholdMultiplier", form.ShiftThresholdMultiplier)
		addNum("minShiftInterval", form.MinShiftInterval)
		if form.Strategy == "grid_guarded" {
			addNum("lookback", form.Lookback)
			addNum("maxTrendPct", form.MaxTrendPct)
			addNum("maxVolPct", form.MaxVolPct)
		}
	case "dca":
		addNum("buyQuote", form.BuyQuote)
		addNum("dropStepPct", form.DropStepPct)
		addNum("takeProfitPct", form.TakeProfitPct)
		params["buyOnInit"] = form.BuyOnInit != "false"
	case "momentum":
		addNum("fastTicks", form.FastTicks)
		addNum("slowTicks", form.SlowTicks)
		addNum("tradeQuote", form.TradeQuote)
		addNum("thresholdPct", form.ThresholdPct)
	}
	res, err := s.backtestFn(r.Context(), BacktestParams{
		Symbol:      form.Symbol,
		Strategy:    form.Strategy,
		Params:      params,
		Interval:    interval,
		Limit:       limit,
		Regime:      form.Regime,
		BudgetQuote: parseF(form.BudgetQuote),
		BudgetBase:  parseF(form.BudgetBase),
		PriceRange:  parseF(form.PriceRange),
		GridSize:    parseI(form.GridSize),
		TradeAmount: parseF(form.TradeAmount),
		Fee:         parseF(form.Fee),
	})
	if err != nil {
		data.Error = err.Error()
		s.render(w, "backtest", data)
		return
	}
	data.HasResult = true
	data.Result = res
	s.render(w, "backtest", data)
}

// ---- Settings ----

type settingsData struct {
	Limits  manager.RiskLimits
	Message string
	Error   string
}

func (s *Server) handleSettings(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "settings", settingsData{Limits: s.mgr.Limits()})
}

func (s *Server) handleUISettings(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	l := manager.RiskLimits{
		MaxBots:              parseI(r.FormValue("maxBots")),
		MaxPerBotBudget:      parseF(r.FormValue("maxPerBotBudget")),
		MaxTotalBudgetPct:    parseF(r.FormValue("maxTotalBudgetPct")),
		MaxPairExposure:      parseF(r.FormValue("maxPairExposure")),
		GlobalMaxDrawdownPct: parseF(r.FormValue("globalMaxDrawdownPct")),
	}
	s.mgr.UpdateLimits("ui", l)
	if s.settingsSaver != nil {
		if err := s.settingsSaver(l); err != nil {
			s.render(w, "settings", settingsData{Limits: l, Error: err.Error()})
			return
		}
	}
	s.render(w, "settings", settingsData{Limits: l, Message: "Saved."})
}
