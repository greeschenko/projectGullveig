package web

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/manager"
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
}

func New(mgr *manager.Manager, bus *events.Bus) *Server {
	return &Server{
		mgr:  mgr,
		hub:  NewHub(bus),
		tmpl: template.Must(template.ParseFS(templatesFS, "templates/*.html")),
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
	mux.HandleFunc("GET /ui/bots", s.handleUIBots)
	mux.HandleFunc("POST /ui/bots", s.handleUIStart)
	mux.HandleFunc("DELETE /ui/bots/{id}", s.handleUIStop)
	mux.HandleFunc("POST /ui/emergency-stop", s.handleUIEmergencyStop)
	mux.HandleFunc("POST /ui/resume", s.handleUIResume)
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
	NetWorth       float64
	Realized       float64
	Unrealized     float64
	Error          string
}

func (s *Server) buildData(errMsg string) dashboardData {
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
	p := s.mgr.Portfolio()
	return dashboardData{
		Bots:           rows,
		ReservedQuote:  s.mgr.ReservedQuote(),
		AvailableQuote: s.mgr.AvailableQuote(),
		NetWorth:       p.TotalNetWorth,
		Realized:       p.Realized,
		Unrealized:     p.Unrealized,
		Error:          errMsg,
	}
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
	req := manager.StartRequest{
		Symbol:      r.FormValue("symbol"),
		Strategy:    r.FormValue("strategy"),
		BudgetQuote: parseF(r.FormValue("budgetQuote")),
		BudgetBase:  parseF(r.FormValue("budgetBase")),
		StartPrice:  parseF(r.FormValue("startPrice")),
		Interval:    15 * time.Second,
		Params: map[string]any{
			"priceRange":  parseF(r.FormValue("priceRange")),
			"gridSize":    parseF(r.FormValue("gridSize")),
			"tradeAmount": parseF(r.FormValue("tradeAmount")),
		},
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

func (s *Server) render(w http.ResponseWriter, name string, data dashboardData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func parseF(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}
