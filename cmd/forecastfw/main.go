package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/forecast"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/utils"
)

type csvSink struct {
	f *os.File
	w *csv.Writer
}

func openCSV(path string, header []string) (*csvSink, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	w := csv.NewWriter(f)
	if err := w.Write(header); err != nil {
		f.Close()
		return nil, err
	}
	w.Flush()
	return &csvSink{f: f, w: w}, nil
}

func (c *csvSink) row(vals []string) {
	_ = c.w.Write(vals)
	c.w.Flush()
	_ = c.f.Sync()
}

func (c *csvSink) Close() {
	if c == nil {
		return
	}
	c.w.Flush()
	_ = c.f.Sync()
	_ = c.f.Close()
}

type seriesState struct {
	symbol      string
	lastBarTime time.Time
	lastBars    []exchange.Kline
	lastPrice   float64
	pending     []forecast.Prediction
	pendingNews []news.SnapshotPrediction
}

type runSummary struct {
	UpdatedAt       time.Time                    `json:"updatedAt"`
	Interval        string                       `json:"interval"`
	Symbols         []string                     `json:"symbols"`
	HorizonBars     int                          `json:"horizonBars"`
	NewsHorizonBars int                          `json:"newsHorizonBars"`
	Forecast        forecast.ForwardSummary      `json:"forecast"`
	ForecastPending int                          `json:"forecastPending"`
	Predictions     int                          `json:"predictions"`
	News            news.SnapshotSummary         `json:"news"`
	NewsPending     int                          `json:"newsPending"`
	NewsSnapshots   int                          `json:"newsSnapshots"`
	NewsArticles    int                          `json:"newsArticles"`
	NewsErrors      []news.FeedError             `json:"newsErrors,omitempty"`
	Latest          map[string]forecast.Forecast `json:"latest"`
	NewsLatest      map[string]news.Summary      `json:"newsLatest"`
}

type runner struct {
	endpoint       string
	interval       string
	intervalDur    time.Duration
	symbols        []string
	bars           int
	horizon        int
	newsHorizon    int
	newsWindow     int
	newsThreshold  float64
	fee            float64
	grid           int
	bq, bb, amount float64
	outDir         string
	newsStorePath  string
	feeds          []news.Feed
	client         *http.Client
	newsClient     *http.Client

	states       map[string]*seriesState
	articles     []news.Article
	newsErrors   []news.FeedError
	newsLatest   map[string]news.Summary
	outcomes     []forecast.Outcome
	newsOutcomes []news.SnapshotOutcome
	predictions  int
	newsSnaps    int

	predCSV      *csvSink
	outCSV       *csvSink
	newsSnapCSV  *csvSink
	newsOutCSV   *csvSink
	lastNews     time.Time
	startTime    time.Time
	allowInitial bool
}

func intervalDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid interval %q", s)
	}
	unit := s[len(s)-1]
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid interval %q", s)
	}
	switch unit {
	case 'm':
		return time.Duration(n) * time.Minute, nil
	case 'h':
		return time.Duration(n) * time.Hour, nil
	case 'd':
		return time.Duration(n) * 24 * time.Hour, nil
	case 'w':
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unsupported interval unit in %q", s)
	}
}

func num(raw json.RawMessage) float64 {
	s := strings.Trim(string(raw), `"`)
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func int64num(raw json.RawMessage) int64 {
	s := strings.Trim(string(raw), `"`)
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

// fetchClosedKlines fetches recent candles and drops the still-forming candle so
// the forecast only sees closed bars.
func fetchClosedKlines(ctx context.Context, client *http.Client, endpoint, symbol, interval string, limit int, dur time.Duration, now time.Time) ([]exchange.Kline, error) {
	u := fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=%s&limit=%d",
		strings.TrimRight(endpoint, "/"), symbol, interval, limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from klines endpoint", resp.StatusCode)
	}
	var raw [][]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	out := make([]exchange.Kline, 0, len(raw))
	for _, k := range raw {
		if len(k) < 6 {
			continue
		}
		ot := time.UnixMilli(int64num(k[0])).UTC()
		bar := exchange.Kline{
			OpenTime: ot, Open: num(k[1]), High: num(k[2]), Low: num(k[3]),
			Close: num(k[4]), Volume: num(k[5]),
		}
		if bar.OpenTime.Add(dur).After(now) {
			continue // candle not closed yet
		}
		out = append(out, bar)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenTime.Before(out[j].OpenTime) })
	return out, nil
}

func (r *runner) fwdCfg() forecast.ForwardConfig {
	return forecast.ForwardConfig{
		GridSize: r.grid, FeeRate: r.fee, BudgetQuote: r.bq, BudgetBase: r.bb,
		MaxAmount: r.amount, Horizon: r.horizon,
	}
}

func (r *runner) forecastParams() forecast.Params {
	return forecast.Params{FeeRate: r.fee, GridSize: r.grid}
}

func fmtFloat(v float64, prec int) string {
	return strconv.FormatFloat(v, 'f', prec, 64)
}

func (r *runner) writePrediction(p forecast.Prediction) {
	r.predCSV.row([]string{
		p.Time.Format(time.RFC3339), p.Symbol, p.Interval, p.BarTime.Format(time.RFC3339),
		strconv.Itoa(p.Horizon), fmtFloat(p.Price, 6), p.Regime, strconv.FormatBool(p.GridViable),
		p.Direction, fmtFloat(p.DirectionScore, 4), fmtFloat(p.DirectionConfidence, 4),
		fmtFloat(p.VolForecastPct, 4), fmtFloat(p.TrendZ, 4), fmtFloat(p.ATR, 4),
		fmtFloat(p.SuggestedStep, 4), fmtFloat(p.SuggestedPriceRange, 4), p.Reason,
	})
}

func (r *runner) writeOutcome(o forecast.Outcome) {
	r.outCSV.row([]string{
		o.Time.Format(time.RFC3339), o.Symbol, o.Interval, o.BarTime.Format(time.RFC3339),
		strconv.Itoa(o.Horizon), fmtFloat(o.Price, 6), o.Regime, strconv.FormatBool(o.GridViable),
		o.Direction, fmtFloat(o.DirectionScore, 4), fmtFloat(o.VolForecastPct, 4), fmtFloat(o.TrendZ, 4),
		o.EvalBarTime.Format(time.RFC3339), fmtFloat(o.ExitPrice, 6), fmtFloat(o.ReturnPct, 4),
		strconv.FormatBool(o.DirectionApplicable), strconv.FormatBool(o.DirectionHit),
		fmtFloat(o.VolRealizedPct, 4), fmtFloat(o.GridProfit, 4), fmtFloat(o.GridHoldProfit, 4),
		fmtFloat(o.GridAlpha, 4), strconv.Itoa(o.GridFills),
	})
}

func (r *runner) writeNewsSnapshot(p news.SnapshotPrediction) {
	r.newsSnapCSV.row([]string{
		p.Time.Format(time.RFC3339), p.Symbol, p.Interval, p.BarTime.Format(time.RFC3339),
		strconv.Itoa(p.Horizon), fmtFloat(p.Price, 6), strconv.Itoa(p.Articles), strconv.Itoa(p.Relevant),
		fmtFloat(p.Score, 4), fmtFloat(p.MarketScore, 4), p.Label, fmtFloat(p.Threshold, 4),
	})
}

func (r *runner) writeNewsOutcome(o news.SnapshotOutcome) {
	r.newsOutCSV.row([]string{
		o.Time.Format(time.RFC3339), o.Symbol, o.Interval, o.BarTime.Format(time.RFC3339),
		strconv.Itoa(o.Horizon), fmtFloat(o.Price, 6), fmtFloat(o.Score, 4), fmtFloat(o.MarketScore, 4),
		o.Label, strconv.Itoa(o.Relevant), strconv.Itoa(o.Articles),
		o.EvalBarTime.Format(time.RFC3339), fmtFloat(o.ExitPrice, 6), fmtFloat(o.ReturnPct, 4),
		strconv.FormatBool(o.Applicable), strconv.FormatBool(o.Hit), fmtFloat(o.DirectionalReturnPct, 4),
	})
}

func (r *runner) writeSummary(now time.Time) {
	sm := runSummary{
		UpdatedAt: now.UTC(), Interval: r.interval, Symbols: r.symbols,
		HorizonBars: r.horizon, NewsHorizonBars: r.newsHorizon,
		Forecast: forecast.SummarizeForward(r.outcomes), ForecastPending: 0,
		Predictions: r.predictions,
		News:        news.SummarizeSnapshots(r.newsOutcomes, r.fee), NewsPending: r.newsPendingCount(),
		NewsSnapshots: r.newsSnaps, NewsArticles: len(r.articles),
		NewsErrors: r.newsErrors, Latest: map[string]forecast.Forecast{}, NewsLatest: map[string]news.Summary{},
	}
	for _, sym := range r.symbols {
		st := r.states[sym]
		sm.ForecastPending += len(st.pending)
		if len(st.lastBars) > 0 {
			sm.Latest[sym] = forecast.Analyze(sym, r.interval, st.lastBars, r.forecastParams())
		}
		if v, ok := r.newsLatest[sym]; ok {
			sm.NewsLatest[sym] = v
		}
	}
	data, err := json.MarshalIndent(sm, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "summary marshal:", err)
		return
	}
	if err := utils.WriteFileAtomic(filepath.Join(r.outDir, "summary.json"), data, 0644); err != nil {
		fmt.Fprintln(os.Stderr, "summary write:", err)
	}
}

func (r *runner) newsPendingCount() int {
	n := 0
	for _, st := range r.states {
		n += len(st.pendingNews)
	}
	return n
}

func (r *runner) newsStep(ctx context.Context, now time.Time) {
	fctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	fetched, errs := news.HTTPFetcher{Client: r.newsClient}.Fetch(fctx, r.feeds)
	r.newsErrors = errs
	r.lastNews = now
	if len(fetched) > 0 {
		r.articles = news.MergeArticles(r.articles, fetched)
		if err := news.SaveArticles(r.newsStorePath, r.articles); err != nil {
			fmt.Fprintln(os.Stderr, "news store:", err)
		}
	}
	fmt.Printf("[%s] news fetched=%d total=%d errors=%d\n", now.Format("15:04:05"), len(fetched), len(r.articles), len(errs))
}

func (r *runner) step(ctx context.Context, now time.Time) {
	for _, sym := range r.symbols {
		st := r.states[sym]
		bars, err := fetchClosedKlines(ctx, r.client, r.endpoint, sym, r.interval, r.bars+5, r.intervalDur, now)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[%s] %s klines error: %v\n", now.Format("15:04:05"), sym, err)
			continue
		}
		if len(bars) < 30 {
			fmt.Fprintf(os.Stderr, "[%s] %s not enough closed bars (%d)\n", now.Format("15:04:05"), sym, len(bars))
			continue
		}
		st.lastBars = bars
		last := bars[len(bars)-1]
		st.lastPrice = last.Close
		analysisTime := last.OpenTime.Add(r.intervalDur)
		if analysisTime.After(now) {
			analysisTime = now
		}

		if st.lastBarTime.IsZero() || last.OpenTime.After(st.lastBarTime) {
			st.lastBarTime = last.OpenTime
			if !r.allowInitial && analysisTime.Before(r.startTime) {
				continue // first poll mid-bar: wait for a bar that closes after startup
			}
			fc := forecast.Analyze(sym, r.interval, bars, r.forecastParams())
			pred := forecast.PredictionFromForecast(analysisTime, sym, r.interval, r.horizon, fc)
			r.predictions++
			r.writePrediction(pred)
			st.pending = append(st.pending, pred)
			fmt.Printf("[%s] %s pred bar=%s price=%.4f regime=%s viable=%v dir=%s z=%+.2f vol=%.3f%% range=%.4f\n",
				now.Format("15:04:05"), sym, last.OpenTime.Format("01-02 15:04"), last.Close,
				fc.Regime, fc.GridViable, fc.Direction, fc.TrendZ, fc.VolForecastPct, fc.SuggestedPriceRange)

			// News snapshot at bar close, using only articles published <= analysisTime.
			ns := news.Summarize(r.articles, sym, r.newsWindow, analysisTime)
			r.newsLatest[sym] = ns
			snap := news.SnapshotPrediction{
				Time: analysisTime, BarTime: last.OpenTime, Symbol: sym, Interval: r.interval,
				Horizon: r.newsHorizon, Price: last.Close, Score: ns.Score, MarketScore: ns.MarketScore,
				Label: ns.Label, Relevant: ns.Relevant, Articles: ns.Articles, Threshold: r.newsThreshold,
			}
			r.newsSnaps++
			r.writeNewsSnapshot(snap)
			st.pendingNews = append(st.pendingNews, snap)
		}

		// Evaluate pending predictions/news whose horizon has elapsed.
		kept := st.pending[:0]
		for _, p := range st.pending {
			out, ok := forecast.EvaluatePrediction(p, bars, r.fwdCfg())
			if !ok {
				kept = append(kept, p)
				continue
			}
			r.outcomes = append(r.outcomes, out)
			r.writeOutcome(out)
			fmt.Printf("[%s] %s outcome bar=%s ret=%+.2f%% dir=%s hit=%v gridAlpha=%+.4f fills=%d\n",
				now.Format("15:04:05"), sym, out.BarTime.Format("01-02 15:04"), out.ReturnPct,
				out.Direction, out.DirectionHit, out.GridAlpha, out.GridFills)
		}
		st.pending = kept

		keptNews := st.pendingNews[:0]
		for _, p := range st.pendingNews {
			out, ok := news.EvaluateSnapshot(p, bars)
			if !ok {
				keptNews = append(keptNews, p)
				continue
			}
			r.newsOutcomes = append(r.newsOutcomes, out)
			r.writeNewsOutcome(out)
			fmt.Printf("[%s] %s newsOutcome bar=%s score=%+.3f label=%s ret=%+.2f%% applicable=%v hit=%v\n",
				now.Format("15:04:05"), sym, out.BarTime.Format("01-02 15:04"), out.Score, out.Label,
				out.ReturnPct, out.Applicable, out.Hit)
		}
		st.pendingNews = keptNews
	}
	r.writeSummary(now)
}

func parseFeedsFlag(s string) []news.Feed {
	if strings.TrimSpace(s) == "" {
		return news.DefaultFeeds
	}
	var out []news.Feed
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, u := item, item
		if i := strings.Index(item, "="); i > 0 {
			name, u = strings.TrimSpace(item[:i]), strings.TrimSpace(item[i+1:])
		}
		out = append(out, news.Feed{Name: name, URL: u})
	}
	return out
}

func main() {
	symbolsFlag := flag.String("symbols", "ETHUSDT,BTCUSDT,SOLUSDT", "comma-separated symbols")
	interval := flag.String("interval", "15m", "kline interval")
	poll := flag.Duration("poll", 30*time.Second, "poll interval")
	newsPoll := flag.Duration("news-poll", 2*time.Minute, "RSS refresh interval")
	duration := flag.Duration("duration", 8*time.Hour, "total forward run time (0 = until signal)")
	outDir := flag.String("out", "/tmp/opencode/forecast_fw", "output directory")
	endpoint := flag.String("endpoint", "https://api.binance.com", "public kline endpoint")
	bars := flag.Int("bars", 300, "closed bars fetched per poll")
	horizon := flag.Int("horizon", 4, "forecast evaluation horizon in bars")
	newsHorizon := flag.Int("news-horizon", 4, "news snapshot evaluation horizon in bars")
	newsWindow := flag.Int("news-window", 24, "news sentiment window hours")
	newsThreshold := flag.Float64("news-threshold", 0.15, "sentiment threshold for directional news signals")
	fee := flag.Float64("fee", 0.001, "per-side fee fraction")
	gridSize := flag.Int("grid", 20, "grid steps for simulated grid evaluation")
	bq := flag.Float64("bq", 300, "quote budget for simulated grid")
	bb := flag.Float64("bb", 0.15, "base budget for simulated grid")
	amount := flag.Float64("amount", 0.01, "max base qty per simulated grid order")
	feedsFlag := flag.String("feeds", "", "optional comma-separated RSS feeds (name=url)")
	newsStore := flag.String("news-store", "", "news article store (default <out>/news_articles.json)")
	once := flag.Bool("once", false, "fetch/process one cycle and exit (smoke test)")
	flag.Parse()

	dur, err := intervalDuration(*interval)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*outDir, 0755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir:", err)
		os.Exit(1)
	}
	if *newsStore == "" {
		*newsStore = filepath.Join(*outDir, "news_articles.json")
	}
	r := &runner{
		endpoint: *endpoint, interval: *interval, intervalDur: dur,
		symbols: splitSymbols(*symbolsFlag), bars: *bars, horizon: *horizon,
		newsHorizon: *newsHorizon, newsWindow: *newsWindow, newsThreshold: *newsThreshold,
		fee: *fee, grid: *gridSize, bq: *bq, bb: *bb, amount: *amount,
		outDir: *outDir, newsStorePath: *newsStore, feeds: parseFeedsFlag(*feedsFlag),
		client: &http.Client{Timeout: 15 * time.Second}, newsClient: &http.Client{Timeout: 15 * time.Second},
		states: map[string]*seriesState{}, newsLatest: map[string]news.Summary{},
		allowInitial: *once,
	}
	for _, s := range r.symbols {
		r.states[s] = &seriesState{symbol: s}
	}
	if existing, err := news.LoadArticles(*newsStore); err == nil {
		r.articles = existing
	}
	var openErr error
	if r.predCSV, openErr = openCSV(filepath.Join(*outDir, "predictions.csv"), []string{
		"time", "symbol", "interval", "barTime", "horizon", "price", "regime", "gridViable",
		"direction", "directionScore", "directionConfidence", "volForecastPct", "trendZ", "atr",
		"suggestedStep", "suggestedPriceRange", "reason",
	}); openErr != nil {
		fmt.Fprintln(os.Stderr, openErr)
		os.Exit(1)
	}
	defer r.predCSV.Close()
	if r.outCSV, openErr = openCSV(filepath.Join(*outDir, "outcomes.csv"), []string{
		"time", "symbol", "interval", "barTime", "horizon", "price", "regime", "gridViable",
		"direction", "directionScore", "volForecastPct", "trendZ", "evalBarTime", "exitPrice",
		"returnPct", "directionApplicable", "directionHit", "volRealizedPct",
		"gridProfit", "gridHoldProfit", "gridAlpha", "gridFills",
	}); openErr != nil {
		fmt.Fprintln(os.Stderr, openErr)
		os.Exit(1)
	}
	defer r.outCSV.Close()
	if r.newsSnapCSV, openErr = openCSV(filepath.Join(*outDir, "news_snapshots.csv"), []string{
		"time", "symbol", "interval", "barTime", "horizon", "price", "articles", "relevant",
		"score", "marketScore", "label", "threshold",
	}); openErr != nil {
		fmt.Fprintln(os.Stderr, openErr)
		os.Exit(1)
	}
	defer r.newsSnapCSV.Close()
	if r.newsOutCSV, openErr = openCSV(filepath.Join(*outDir, "news_outcomes.csv"), []string{
		"time", "symbol", "interval", "barTime", "horizon", "price", "score", "marketScore",
		"label", "relevant", "articles", "evalBarTime", "exitPrice", "returnPct",
		"applicable", "hit", "directionalReturnPct",
	}); openErr != nil {
		fmt.Fprintln(os.Stderr, openErr)
		os.Exit(1)
	}
	defer r.newsOutCSV.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	start := time.Now().UTC()
	r.startTime = start
	fmt.Printf("forecastfw start: symbols=%v interval=%s horizon=%d newsHorizon=%d duration=%s out=%s\n",
		r.symbols, r.interval, r.horizon, r.newsHorizon, *duration, *outDir)
	r.newsStep(ctx, start)
	r.step(ctx, start)
	if *once {
		fmt.Println("forecastfw once done")
		return
	}

	deadline := start.Add(*duration)
	if *duration <= 0 {
		deadline = start.Add(100 * 365 * 24 * time.Hour)
	}
	tick := time.NewTicker(*poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("forecastfw interrupted, writing summary...")
			r.writeSummary(time.Now().UTC())
			return
		case now := <-tick.C:
			now = now.UTC()
			if now.After(deadline) {
				r.writeSummary(now)
				fmt.Println("forecastfw duration complete")
				return
			}
			if r.lastNews.IsZero() || now.Sub(r.lastNews) >= *newsPoll {
				r.newsStep(ctx, now)
			}
			r.step(ctx, now)
		}
	}
}

func splitSymbols(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.ToUpper(strings.TrimSpace(part))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
