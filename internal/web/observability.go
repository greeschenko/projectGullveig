package web

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"time"

	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/observability"
	"greeschenko/projectGullveig/internal/store"
)

// Observability data sources attached by the daemon (all optional).
type (
	AuditFunc           func(limit int) ([]store.AuditRecord, error)
	TradesFunc          func(botID string, limit int) ([]store.TradeRecord, error)
	DecisionsFunc       func(limit int) ([]store.DecisionRecord, error)
	EquityTotalsFunc    func(limit int) ([]store.EquityTotal, error)
	LogFunc             func(lines int) ([]string, error)
	ForecastFunc        func(ctx context.Context, symbol, interval string) (forecast.Forecast, error)
	NewsFunc            func(ctx context.Context, symbol string, windowHours int) (news.Summary, error)
	ReconcileStatusFunc func() observability.ReconcileStatus
	AlertsFunc          func(limit int) []observability.Alert
	ForwardFunc         func() []observability.ForwardRun
)

// SetAudit attaches an audit-log source.
func (s *Server) SetAudit(f AuditFunc) { s.audit = f }

// SetTrades attaches a trades source.
func (s *Server) SetTrades(f TradesFunc) { s.trades = f }

// SetDecisions attaches an agent decisions source.
func (s *Server) SetDecisions(f DecisionsFunc) { s.decisions = f }

// SetEquityTotals attaches an aggregated equity-history source.
func (s *Server) SetEquityTotals(f EquityTotalsFunc) { s.equityTotals = f }

// SetLogs attaches a log tail source.
func (s *Server) SetLogs(f LogFunc) { s.logs = f }

// SetForecast attaches a forecast source.
func (s *Server) SetForecast(f ForecastFunc) { s.forecastFn = f }

// SetNews attaches a news sentiment source.
func (s *Server) SetNews(f NewsFunc) { s.newsFn = f }

// SetReconcileStatus attaches a latest-reconcile source.
func (s *Server) SetReconcileStatus(f ReconcileStatusFunc) { s.reconcileStatus = f }

// SetAlerts attaches an alerts source.
func (s *Server) SetAlerts(f AlertsFunc) { s.alerts = f }

// SetForward attaches a forward-run summary source.
func (s *Server) SetForward(f ForwardFunc) { s.forward = f }

type statusData struct {
	Risk         manager.RiskStatus
	Reconcile    observability.ReconcileStatus
	HasReconcile bool
	Alerts       []observability.Alert
	Now          time.Time
}

func (s *Server) buildStatusData() statusData {
	risk := s.mgr.Status()
	data := statusData{Risk: risk, Now: time.Now().UTC()}
	if s.reconcileStatus != nil {
		data.Reconcile = s.reconcileStatus()
		data.HasReconcile = !data.Reconcile.CheckedAt.IsZero() || data.Reconcile.Error != ""
	}
	if s.alerts != nil {
		data.Alerts = s.alerts(5)
	}
	return data
}

func (s *Server) handleUIStatus(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "status", s.buildStatusData())
}

type auditPageData struct {
	Records []store.AuditRecord
	Error   string
}

func (s *Server) handleAuditPage(w http.ResponseWriter, _ *http.Request) {
	var data auditPageData
	if s.audit == nil {
		data.Error = "audit source not configured"
	} else {
		recs, err := s.audit(200)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Records = recs
		}
	}
	s.render(w, "audit", data)
}

type tradesPageData struct {
	Trades []store.TradeRecord
	Bot    string
	Error  string
}

func (s *Server) handleTradesPage(w http.ResponseWriter, r *http.Request) {
	bot := r.URL.Query().Get("bot")
	data := tradesPageData{Bot: bot}
	if s.trades == nil {
		data.Error = "trades source not configured"
	} else {
		trs, err := s.trades(bot, 200)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Trades = trs
		}
	}
	s.render(w, "trades", data)
}

type decisionsPageData struct {
	Decisions []store.DecisionRecord
	Error     string
}

func (s *Server) handleDecisionsPage(w http.ResponseWriter, _ *http.Request) {
	var data decisionsPageData
	if s.decisions == nil {
		data.Error = "decisions source not configured"
	} else {
		recs, err := s.decisions(200)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Decisions = recs
		}
	}
	s.render(w, "decisions", data)
}

type historyPageData struct {
	Points     []store.EquityTotal
	PointsJSON template.JS
	Error      string
}

func (s *Server) handleHistoryPage(w http.ResponseWriter, _ *http.Request) {
	data := historyPageData{PointsJSON: template.JS("[]")}
	if s.equityTotals == nil {
		data.Error = "equity history not configured"
	} else {
		pts, err := s.equityTotals(1000)
		if err != nil {
			data.Error = err.Error()
		} else {
			data.Points = pts
			if b, err := json.Marshal(pts); err == nil {
				data.PointsJSON = template.JS(b)
			}
		}
	}
	s.render(w, "history", data)
}

type forecastNewsRow struct {
	Symbol      string
	HasForecast bool
	F           forecast.Forecast
	ErrForecast string
	HasNews     bool
	News        news.Summary
	ErrNews     string
}

type forwardView struct {
	Name       string
	UpdatedAt  string
	ReceivedAt time.Time
	Stale      bool
	Pretty     string
}

type forecastPageData struct {
	Rows    []forecastNewsRow
	Forward []forwardView
	Error   string
}

func (s *Server) handleForecastPage(w http.ResponseWriter, r *http.Request) {
	var data forecastPageData
	for _, sym := range s.symbols {
		row := forecastNewsRow{Symbol: sym}
		if s.forecastFn == nil {
			row.ErrForecast = "forecast source not configured"
		} else if fc, err := s.forecastFn(r.Context(), sym, "1h"); err != nil {
			row.ErrForecast = err.Error()
		} else {
			row.HasForecast = true
			row.F = fc
		}
		if s.newsFn == nil {
			row.ErrNews = "news source not configured"
		} else if ns, err := s.newsFn(r.Context(), sym, 24); err != nil {
			row.ErrNews = err.Error()
		} else {
			row.HasNews = true
			row.News = ns
		}
		data.Rows = append(data.Rows, row)
	}
	if s.forward != nil {
		for _, run := range s.forward() {
			var pretty []byte
			if len(run.Summary) > 0 {
				var v any
				if json.Unmarshal(run.Summary, &v) == nil {
					pretty, _ = json.MarshalIndent(v, "", "  ")
				}
			}
			if len(pretty) == 0 {
				pretty = run.Summary
			}
			data.Forward = append(data.Forward, forwardView{
				Name: run.Name, UpdatedAt: run.UpdatedAt, ReceivedAt: run.ReceivedAt,
				Stale: run.Stale, Pretty: string(pretty),
			})
		}
	}
	s.render(w, "forecast", data)
}

type logsPageData struct {
	Lines []string
	Error string
}

func (s *Server) handleLogsPage(w http.ResponseWriter, _ *http.Request) {
	var data logsPageData
	if s.logs == nil {
		data.Error = "log source not configured"
	} else if lines, err := s.logs(300); err != nil {
		data.Error = err.Error()
	} else {
		data.Lines = lines
	}
	s.render(w, "logs", data)
}

type alertsPageData struct {
	Alerts []observability.Alert
	Error  string
}

func (s *Server) handleAlertsPage(w http.ResponseWriter, _ *http.Request) {
	var data alertsPageData
	if s.alerts == nil {
		data.Error = "alerts source not configured"
	} else {
		data.Alerts = s.alerts(100)
	}
	s.render(w, "alerts", data)
}
