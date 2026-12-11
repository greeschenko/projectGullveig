package web

import (
	"embed"
	"html/template"
	"net/http"

	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/manager"
)

//go:embed templates/index.html
var templatesFS embed.FS

// Server serves the dashboard and the WebSocket event stream.
type Server struct {
	mgr  *manager.Manager
	hub  *Hub
	tmpl *template.Template
}

func New(mgr *manager.Manager, bus *events.Bus) *Server {
	return &Server{
		mgr:  mgr,
		hub:  NewHub(bus),
		tmpl: template.Must(template.ParseFS(templatesFS, "templates/index.html")),
	}
}

// Hub exposes the WebSocket hub (for lifecycle/shutdown).
func (s *Server) Hub() *Hub { return s.hub }

// Register adds dashboard and WebSocket routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /ws", s.hub.ServeWS)
	mux.HandleFunc("GET /{$}", s.handleDashboard)
}

type botRow struct {
	ID          string
	Symbol      string
	Strategy    string
	Running     bool
	BudgetQuote float64
	BudgetBase  float64
	Realized    float64
}

type dashboardData struct {
	Bots           []botRow
	ReservedQuote  float64
	AvailableQuote float64
}

func (s *Server) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	recs := s.mgr.List()
	rows := make([]botRow, 0, len(recs))
	for _, r := range recs {
		st := r.Bot.Status()
		rows = append(rows, botRow{
			ID:          r.ID,
			Symbol:      r.Symbol,
			Strategy:    r.Strategy,
			Running:     st.Running,
			BudgetQuote: r.BudgetQuote,
			BudgetBase:  r.BudgetBase,
			Realized:    r.Ledger.Realized(),
		})
	}
	data := dashboardData{
		Bots:           rows,
		ReservedQuote:  s.mgr.ReservedQuote(),
		AvailableQuote: s.mgr.AvailableQuote(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
