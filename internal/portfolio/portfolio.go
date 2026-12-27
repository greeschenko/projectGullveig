// Package portfolio tracks account-level portfolio equity in USDT, persists
// snapshot history/baseline and computes period statistics.
package portfolio

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/store"
)

const (
	SourceAuto   = "auto"
	SourceManual = "manual"
	SourceRebase = "rebase"

	maxStatsPoints = 240
	historyPoints  = 600
)

// Asset is one valued portfolio component.
type Asset struct {
	Asset  string  `json:"asset"`
	Symbol string  `json:"symbol,omitempty"`
	Amount float64 `json:"amount"`
	Price  float64 `json:"price"`
	Value  float64 `json:"value"`
}

// Snapshot is the current managed portfolio value in USDT.
type Snapshot struct {
	Time      time.Time `json:"time"`
	Total     float64   `json:"total"`
	Quote     float64   `json:"quote"`
	BaseValue float64   `json:"baseValue"`
	Priced    bool      `json:"priced"`
	Unpriced  []string  `json:"unpriced,omitempty"`
	Assets    []Asset   `json:"assets,omitempty"`
}

// FromGlobalEquity converts the manager's managed equity calculation into a
// portfolio snapshot.
func FromGlobalEquity(eq manager.GlobalEquity, ts time.Time) Snapshot {
	out := Snapshot{
		Time: ts, Total: eq.Total, Quote: eq.Quote, BaseValue: eq.BaseValue,
		Priced: eq.Priced, Unpriced: append([]string(nil), eq.Unpriced...),
	}
	for _, a := range eq.Assets {
		out.Assets = append(out.Assets, Asset{Asset: a.Asset, Symbol: a.Symbol, Amount: a.Amount, Price: a.Price, Value: a.Value})
	}
	return out
}

// Baseline is the persisted starting portfolio value used for all-time stats.
type Baseline struct {
	StartedAt time.Time `json:"startedAt"`
	Equity    float64   `json:"equity"`
	Quote     float64   `json:"quote,omitempty"`
	BaseValue float64   `json:"baseValue,omitempty"`
	Assets    []Asset   `json:"assets,omitempty"`
	Source    string    `json:"source"` // auto | manual | rebase
	Note      string    `json:"note,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	SetAt     time.Time `json:"setAt,omitempty"`
	Mode      string    `json:"mode,omitempty"`
}

// Point is one chart/stat point.
type Point struct {
	Time      time.Time `json:"time"`
	Total     float64   `json:"total"`
	Quote     float64   `json:"quote,omitempty"`
	BaseValue float64   `json:"baseValue,omitempty"`
}

// Trading summarizes executed trading activity for the selected period.
type Trading struct {
	Trades        int     `json:"trades"`
	Buys          int     `json:"buys"`
	Sells         int     `json:"sells"`
	Winners       int     `json:"winners"`
	Losers        int     `json:"losers"`
	WinRate       float64 `json:"winRate"`
	Fees          float64 `json:"fees"`
	Volume        float64 `json:"volume"`
	RealizedGross float64 `json:"realizedGross"`
	RealizedNet   float64 `json:"realizedNet"`
}

// Stats is the portfolio statistics response.
type Stats struct {
	AsOf              time.Time `json:"asOf"`
	Current           Snapshot  `json:"current"`
	Baseline          *Baseline `json:"baseline,omitempty"`
	HasBaseline       bool      `json:"hasBaseline"`
	TotalPnL          float64   `json:"totalPnl"`
	TotalReturnPct    float64   `json:"totalReturnPct"`
	Period            string    `json:"period"`
	PeriodFrom        time.Time `json:"periodFrom,omitempty"`
	PeriodStartEquity float64   `json:"periodStartEquity,omitempty"`
	PeriodPnL         float64   `json:"periodPnl"`
	PeriodReturnPct   float64   `json:"periodReturnPct"`
	Peak              float64   `json:"peak"`
	PeakAt            time.Time `json:"peakAt,omitempty"`
	Drawdown          float64   `json:"drawdown"`
	DrawdownPct       float64   `json:"drawdownPct"`
	MaxDrawdown       float64   `json:"maxDrawdown"`
	MaxDrawdownPct    float64   `json:"maxDrawdownPct"`
	MaxDrawdownAt     time.Time `json:"maxDrawdownAt,omitempty"`
	Points            []Point   `json:"points,omitempty"`
	Trading           *Trading  `json:"trading,omitempty"`
}

// Service records portfolio snapshots and computes stats.
type Service struct {
	mu             sync.Mutex
	baseline       *Baseline
	baselineSaved  bool
	lastSnapshot   *Snapshot
	lastSaved      time.Time
	lastSavedTotal float64
	now            func() time.Time
	mode           string
	sampleInterval time.Duration

	saveSnapshot func(store.PortfolioEquity) error
	saveBaseline func(Baseline) error
	history      func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error)
	trading      func(from, to time.Time) (Trading, error)
	audit        func(actor, action, detail string, ts time.Time)
}

// NewService creates a portfolio statistics service (default 60s sampling).
func NewService() *Service {
	return &Service{now: time.Now, sampleInterval: time.Minute}
}

func (s *Service) SetNow(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}
func (s *Service) SetMode(mode string) {
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
}
func (s *Service) SetSampleInterval(d time.Duration) {
	if d > 0 {
		s.sampleInterval = d
	}
}
func (s *Service) SetSaveSnapshot(fn func(store.PortfolioEquity) error) {
	s.mu.Lock()
	s.saveSnapshot = fn
	s.mu.Unlock()
}
func (s *Service) SetSaveBaseline(fn func(Baseline) error) {
	s.mu.Lock()
	s.saveBaseline = fn
	s.mu.Unlock()
}
func (s *Service) SetHistory(fn func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error)) {
	s.mu.Lock()
	s.history = fn
	s.mu.Unlock()
}
func (s *Service) SetTrading(fn func(from, to time.Time) (Trading, error)) {
	s.mu.Lock()
	s.trading = fn
	s.mu.Unlock()
}
func (s *Service) SetAudit(fn func(actor, action, detail string, ts time.Time)) {
	s.mu.Lock()
	s.audit = fn
	s.mu.Unlock()
}

func copySnapshot(in Snapshot) Snapshot {
	out := in
	out.Unpriced = append([]string(nil), in.Unpriced...)
	if in.Assets != nil {
		out.Assets = append([]Asset(nil), in.Assets...)
	}
	return out
}

func copyBaseline(in *Baseline) *Baseline {
	if in == nil {
		return nil
	}
	cp := *in
	if in.Assets != nil {
		cp.Assets = append([]Asset(nil), in.Assets...)
	}
	return &cp
}

func baselineFromSnapshot(snap Snapshot, source, actor, note string, setAt time.Time, mode string) Baseline {
	started := snap.Time
	if started.IsZero() {
		started = setAt
	}
	return Baseline{
		StartedAt: started, Equity: snap.Total, Quote: snap.Quote, BaseValue: snap.BaseValue,
		Assets: append([]Asset(nil), snap.Assets...), Source: source, Note: note,
		Actor: actor, SetAt: setAt, Mode: mode,
	}
}

// LoadBaselineJSON restores the persisted baseline.
func (s *Service) LoadBaselineJSON(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var b Baseline
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return err
	}
	if b.Equity <= 0 {
		return fmt.Errorf("invalid portfolio baseline equity %v", b.Equity)
	}
	s.mu.Lock()
	s.baseline = &b
	s.baselineSaved = true
	s.mu.Unlock()
	return nil
}

// Baseline returns a copy of the active baseline.
func (s *Service) Baseline() (Baseline, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.baseline == nil {
		return Baseline{}, false
	}
	return *copyBaseline(s.baseline), true
}

// CurrentSnapshot returns the last recorded snapshot.
func (s *Service) CurrentSnapshot() (Snapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSnapshot == nil {
		return Snapshot{}, false
	}
	return copySnapshot(*s.lastSnapshot), true
}

// Record ingests one manager equity snapshot. The first priced snapshot
// creates and persists the baseline; subsequent priced snapshots are sampled
// (default every minute, or on a >=0.5% move) into account-level history.
func (s *Service) Record(snapshot Snapshot) error {
	if s == nil || !snapshot.Priced {
		return nil
	}
	if snapshot.Time.IsZero() {
		snapshot.Time = s.now().UTC()
	}
	snap := copySnapshot(snapshot)

	s.mu.Lock()
	now := s.now().UTC()
	s.lastSnapshot = &snap
	var baseToSave *Baseline
	if s.baseline == nil {
		b := baselineFromSnapshot(snap, SourceAuto, "system", "", now, s.mode)
		s.baseline = &b
		s.baselineSaved = false
	}
	if !s.baselineSaved {
		baseToSave = copyBaseline(s.baseline)
	}
	shouldSave := s.lastSaved.IsZero() || snap.Time.Sub(s.lastSaved) >= s.sampleInterval
	if !shouldSave && s.lastSavedTotal > 0 {
		change := math.Abs(snap.Total-s.lastSavedTotal) / math.Max(math.Abs(s.lastSavedTotal), 1)
		if change >= 0.005 && snap.Time.Sub(s.lastSaved) >= 10*time.Second {
			shouldSave = true
		}
	}
	var snapToSave *store.PortfolioEquity
	if shouldSave {
		assetsJSON, _ := json.Marshal(snap.Assets)
		rec := store.PortfolioEquity{
			TS: snap.Time, Total: snap.Total, Quote: snap.Quote, BaseValue: snap.BaseValue,
			Priced: snap.Priced, AssetsJSON: string(assetsJSON),
		}
		snapToSave = &rec
	}
	saveBase, saveSnap, audit := s.saveBaseline, s.saveSnapshot, s.audit
	s.mu.Unlock()

	if baseToSave != nil {
		if saveBase != nil {
			if err := saveBase(*baseToSave); err != nil {
				return err
			}
		}
		s.mu.Lock()
		s.baselineSaved = true
		s.mu.Unlock()
		if audit != nil {
			audit("system", "portfolio.baseline_set", fmt.Sprintf("auto baseline %.4f USDT started %s", baseToSave.Equity, baseToSave.StartedAt.Format(time.RFC3339)), now)
		}
	}
	if snapToSave != nil && saveSnap != nil {
		if err := saveSnap(*snapToSave); err != nil {
			return err
		}
	}
	if snapToSave != nil {
		s.mu.Lock()
		s.lastSaved = snap.Time
		s.lastSavedTotal = snap.Total
		s.mu.Unlock()
	}
	return nil
}

// SetBaseline sets a manual starting portfolio value in USDT.
func (s *Service) SetBaseline(amount float64, startedAt time.Time, note, actor string) (Baseline, error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return Baseline{}, fmt.Errorf("baseline equity must be > 0")
	}
	now := s.now().UTC()
	if startedAt.IsZero() {
		startedAt = now
	}
	if actor == "" {
		actor = "user"
	}
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	b := Baseline{
		StartedAt: startedAt.UTC(), Equity: amount, Quote: amount, Source: SourceManual,
		Note: note, Actor: actor, SetAt: now, Mode: mode,
	}
	s.mu.Lock()
	save := s.saveBaseline
	audit := s.audit
	s.mu.Unlock()
	if save != nil {
		if err := save(b); err != nil {
			return Baseline{}, err
		}
	}
	s.mu.Lock()
	s.baseline = &b
	s.baselineSaved = true
	s.mu.Unlock()
	if audit != nil {
		audit(actor, "portfolio.baseline_set", fmt.Sprintf("manual baseline %.4f USDT started %s note=%q", b.Equity, b.StartedAt.Format(time.RFC3339), note), now)
	}
	return *copyBaseline(&b), nil
}

// Rebase sets the baseline to the last observed portfolio snapshot.
func (s *Service) Rebase(actor, note string) (Baseline, error) {
	s.mu.Lock()
	snap := s.lastSnapshot
	if snap == nil || !snap.Priced || snap.Total <= 0 {
		s.mu.Unlock()
		return Baseline{}, errors.New("no priced portfolio snapshot available to rebase")
	}
	cp := copySnapshot(*snap)
	now := s.now().UTC()
	mode := s.mode
	save := s.saveBaseline
	audit := s.audit
	s.mu.Unlock()
	if actor == "" {
		actor = "user"
	}
	b := baselineFromSnapshot(cp, SourceRebase, actor, note, now, mode)
	b.StartedAt = now
	if save != nil {
		if err := save(b); err != nil {
			return Baseline{}, err
		}
	}
	s.mu.Lock()
	s.baseline = &b
	s.baselineSaved = true
	s.mu.Unlock()
	if audit != nil {
		audit(actor, "portfolio.baseline_set", fmt.Sprintf("rebase baseline %.4f USDT note=%q", b.Equity, note), now)
	}
	return *copyBaseline(&b), nil
}

// NormalizePeriod validates a stats period label.
func NormalizePeriod(p string) (string, time.Duration) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "24h", "1d", "day":
		return "24h", 24 * time.Hour
	case "7d", "week":
		return "7d", 7 * 24 * time.Hour
	case "30d", "month":
		return "30d", 30 * 24 * time.Hour
	default:
		return "all", 0
	}
}

func addPoint(points []Point, p Point) []Point {
	if p.Time.IsZero() {
		return points
	}
	if len(points) > 0 {
		last := points[len(points)-1]
		if last.Time.Equal(p.Time) {
			points[len(points)-1] = p
			return points
		}
		if p.Time.Before(last.Time) {
			points = append(points, p)
			sort.SliceStable(points, func(i, j int) bool { return points[i].Time.Before(points[j].Time) })
			return points
		}
	}
	return append(points, p)
}

func downsamplePoints(in []Point, max int) []Point {
	if max <= 0 || len(in) <= max {
		return in
	}
	out := make([]Point, 0, max)
	last := len(in) - 1
	for i := 0; i < max; i++ {
		idx := last
		if max > 1 {
			idx = i * last / (max - 1)
		}
		out = append(out, in[idx])
	}
	return out
}

// Stats builds portfolio statistics for the selected period using current
// snapshot, persisted baseline and history.
func (s *Service) Stats(current Snapshot, period string) (Stats, error) {
	periodLabel, dur := NormalizePeriod(period)
	now := s.now().UTC()
	s.mu.Lock()
	baseline := copyBaseline(s.baseline)
	last := s.lastSnapshot
	if last != nil {
		lastCopy := copySnapshot(*last)
		last = &lastCopy
	}
	historyFn := s.history
	tradingFn := s.trading
	s.mu.Unlock()

	if current.Time.IsZero() || (!current.Priced && last != nil && last.Priced) {
		if last != nil {
			current = copySnapshot(*last)
		}
	}
	current = copySnapshot(current)
	if current.Time.IsZero() {
		current.Time = now
	}
	asOf := current.Time
	if asOf.IsZero() {
		asOf = now
	}
	hasBaseline := baseline != nil && baseline.Equity > 0
	requestedFrom := time.Time{}
	if dur > 0 {
		requestedFrom = asOf.Add(-dur)
	}
	periodFrom := requestedFrom
	if periodLabel == "all" {
		periodFrom = time.Time{}
		if hasBaseline {
			periodFrom = baseline.StartedAt
		}
	} else if hasBaseline && baseline.StartedAt.After(periodFrom) {
		periodFrom = baseline.StartedAt
	}
	histFrom := requestedFrom
	if hasBaseline && (histFrom.IsZero() || baseline.StartedAt.Before(histFrom)) {
		histFrom = baseline.StartedAt
	}
	var hist []store.PortfolioEquity
	if historyFn != nil {
		var err error
		hist, err = historyFn(histFrom, asOf, 0, historyPoints)
		if err != nil {
			return Stats{}, err
		}
	}
	allPoints := make([]Point, 0, len(hist)+2)
	if hasBaseline {
		allPoints = addPoint(allPoints, Point{Time: baseline.StartedAt, Total: baseline.Equity, Quote: baseline.Quote, BaseValue: baseline.BaseValue})
	}
	for _, h := range hist {
		if !h.Priced {
			continue
		}
		allPoints = addPoint(allPoints, Point{Time: h.TS, Total: h.Total, Quote: h.Quote, BaseValue: h.BaseValue})
	}
	allPoints = addPoint(allPoints, Point{Time: asOf, Total: current.Total, Quote: current.Quote, BaseValue: current.BaseValue})

	// Drawdown series starts at baseline (or period start / earliest data).
	ddStart := histFrom
	if hasBaseline {
		ddStart = baseline.StartedAt
	}
	var ddSeries []Point
	for _, p := range allPoints {
		if !ddStart.IsZero() && p.Time.Before(ddStart) {
			continue
		}
		ddSeries = append(ddSeries, p)
	}
	if len(ddSeries) == 0 {
		ddSeries = []Point{{Time: asOf, Total: current.Total}}
	}
	peak, peakAt := 0.0, time.Time{}
	maxDD, maxDDPct := 0.0, 0.0
	var maxDDAt time.Time
	for _, p := range ddSeries {
		if p.Total > peak {
			peak = p.Total
			peakAt = p.Time
		}
		dd := peak - p.Total
		ddPct := 0.0
		if peak > 0 {
			ddPct = dd / peak * 100
		}
		if dd > maxDD {
			maxDD = dd
			maxDDPct = ddPct
			maxDDAt = p.Time
		}
	}
	drawdown := peak - current.Total
	if drawdown < 0 {
		drawdown = 0
	}
	drawdownPct := 0.0
	if peak > 0 {
		drawdownPct = drawdown / peak * 100
	}

	// Period start equity: baseline for all-time, otherwise value nearest periodFrom.
	startEquity := 0.0
	if periodLabel == "all" {
		if hasBaseline {
			startEquity = baseline.Equity
		} else if len(allPoints) > 0 {
			startEquity = allPoints[0].Total
		} else {
			startEquity = current.Total
		}
	} else {
		found := false
		var lastBefore *Point
		for i := range allPoints {
			p := allPoints[i]
			if !p.Time.After(periodFrom) {
				cp := p
				lastBefore = &cp
				continue
			}
			if lastBefore == nil {
				startEquity = p.Total
				found = true
			}
			break
		}
		if lastBefore != nil {
			startEquity = lastBefore.Total
			found = true
		}
		if !found {
			if hasBaseline {
				startEquity = baseline.Equity
			} else {
				startEquity = current.Total
			}
		}
	}
	periodPnL := current.Total - startEquity
	periodReturnPct := 0.0
	if startEquity > 0 {
		periodReturnPct = periodPnL / startEquity * 100
	}
	totalPnL, totalReturnPct := 0.0, 0.0
	if hasBaseline {
		totalPnL = current.Total - baseline.Equity
		if baseline.Equity > 0 {
			totalReturnPct = totalPnL / baseline.Equity * 100
		}
	}

	// Chart points: selected period plus one preceding anchor when available.
	chartPts := make([]Point, 0, len(allPoints))
	for _, p := range allPoints {
		if periodLabel == "all" {
			if !hasBaseline || !p.Time.Before(baseline.StartedAt) {
				chartPts = append(chartPts, p)
			}
			continue
		}
		if !p.Time.Before(periodFrom) {
			chartPts = append(chartPts, p)
		}
	}
	if periodLabel != "all" && len(chartPts) > 0 && chartPts[0].Time.After(periodFrom) {
		var anchor *Point
		for i := range allPoints {
			if !allPoints[i].Time.After(periodFrom) {
				cp := allPoints[i]
				anchor = &cp
			}
		}
		if anchor != nil {
			chartPts = append([]Point{*anchor}, chartPts...)
		}
	}
	if len(chartPts) == 0 {
		chartPts = append(chartPts, Point{Time: asOf, Total: current.Total, Quote: current.Quote, BaseValue: current.BaseValue})
	}
	chartPts = downsamplePoints(chartPts, maxStatsPoints)

	var trading *Trading
	if tradingFn != nil {
		tradingFrom := periodFrom
		if periodLabel == "all" && !hasBaseline {
			tradingFrom = time.Time{}
		}
		if tr, err := tradingFn(tradingFrom, asOf); err == nil {
			trading = &tr
		}
	}

	stats := Stats{
		AsOf: asOf, Current: current, Baseline: baseline, HasBaseline: hasBaseline,
		TotalPnL: totalPnL, TotalReturnPct: totalReturnPct,
		Period: periodLabel, PeriodFrom: periodFrom, PeriodStartEquity: startEquity,
		PeriodPnL: periodPnL, PeriodReturnPct: periodReturnPct,
		Peak: peak, PeakAt: peakAt, Drawdown: drawdown, DrawdownPct: drawdownPct,
		MaxDrawdown: maxDD, MaxDrawdownPct: maxDDPct, MaxDrawdownAt: maxDDAt,
		Points: chartPts, Trading: trading,
	}
	return stats, nil
}
