package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/kline"
	"greeschenko/projectGullveig/internal/news"
)

type HorizonStat struct {
	Horizon          int     `json:"horizonBars"`
	N                int     `json:"n"`
	BullishN         int     `json:"bullishN"`
	BearishN         int     `json:"bearishN"`
	NeutralN         int     `json:"neutralN"`
	BullishAvgNetPct float64 `json:"bullishAvgNetPct"`
	BearishAvgNetPct float64 `json:"bearishAvgNetPct"`
	NeutralAvgNetPct float64 `json:"neutralAvgNetPct"`
	BullishHitRate   float64 `json:"bullishHitRate"`
	BearishHitRate   float64 `json:"bearishHitRate"`
	DirectionalN     int     `json:"directionalN"`
	DirectionalHit   float64 `json:"directionalHitRate"`
}

type EventStudy struct {
	Symbol   string        `json:"symbol"`
	Interval string        `json:"interval"`
	Bars     int           `json:"bars"`
	MinScore float64       `json:"minScore"`
	FeeRate  float64       `json:"feeRate"`
	Skipped  int           `json:"skippedOutOfRange"`
	Stats    []HorizonStat `json:"stats"`
	Note     string        `json:"note"`
}

func parseFeeds(s string) []news.Feed {
	if strings.TrimSpace(s) == "" {
		return news.DefaultFeeds
	}
	var out []news.Feed
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, u := "", item
		if i := strings.Index(item, "="); i > 0 {
			name, u = strings.TrimSpace(item[:i]), strings.TrimSpace(item[i+1:])
		}
		if name == "" {
			name = u
		}
		out = append(out, news.Feed{Name: name, URL: u})
	}
	return out
}

func parseInts(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		n := 0
		ok := false
		for _, r := range strings.TrimSpace(part) {
			if r >= '0' && r <= '9' {
				n = n*10 + int(r-'0')
				ok = true
			} else {
				ok = false
				break
			}
		}
		if ok && n > 0 {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func runEventStudy(arts []news.Article, ks []exchange.Kline, symbol, interval string, horizons []int, minScore, fee float64, now time.Time) EventStudy {
	es := EventStudy{
		Symbol: symbol, Interval: interval, Bars: len(ks), MinScore: minScore, FeeRate: fee,
		Note: "causal: entry at first bar open with OpenTime >= publishedAt; net return subtracts 2*fee per event; bearish events assume a short for directional evaluation; live RSS snapshot has a small sample",
	}
	if len(ks) == 0 || len(horizons) == 0 {
		return es
	}
	type acc struct {
		n       int
		netSum  float64
		hits    int
		dirN    int
		dirHits int
	}
	totals := map[int]*acc{}
	for _, h := range horizons {
		totals[h] = &acc{}
	}
	var breakdown map[int]map[string]*acc
	breakdown = map[int]map[string]*acc{}
	for _, h := range horizons {
		breakdown[h] = map[string]*acc{"bullish": {}, "bearish": {}, "neutral": {}}
	}

	for _, a := range arts {
		if a.PublishedAt.IsZero() || a.PublishedAt.After(now) {
			continue
		}
		idx := sort.Search(len(ks), func(i int) bool { return !ks[i].OpenTime.Before(a.PublishedAt) })
		if idx >= len(ks) {
			es.Skipped++
			continue
		}
		entry := ks[idx].Open
		if entry <= 0 {
			es.Skipped++
			continue
		}
		label := news.LabelNeutral
		if a.Sentiment >= minScore {
			label = news.LabelBullish
		} else if a.Sentiment <= -minScore {
			label = news.LabelBearish
		}
		used := false
		for _, h := range horizons {
			if idx+h >= len(ks) {
				continue
			}
			used = true
			exit := ks[idx+h].Close
			r := exit/entry - 1
			dir := r
			if label == news.LabelBearish {
				dir = -r
			}
			net := dir - 2*fee
			cell := breakdown[h][label]
			cell.n++
			cell.netSum += net * 100
			if net > 0 {
				cell.hits++
			}
			t := totals[h]
			t.n++
			if label != news.LabelNeutral {
				t.dirN++
				if net > 0 {
					t.dirHits++
				}
			}
		}
		if !used {
			es.Skipped++
		}
	}
	for _, h := range horizons {
		st := HorizonStat{Horizon: h}
		b := breakdown[h]["bullish"]
		s := breakdown[h]["bearish"]
		n := breakdown[h]["neutral"]
		st.BullishN, st.BearishN, st.NeutralN = b.n, s.n, n.n
		st.N = b.n + s.n + n.n
		if b.n > 0 {
			st.BullishAvgNetPct = round2(b.netSum / float64(b.n))
			st.BullishHitRate = round2(float64(b.hits) / float64(b.n) * 100)
		}
		if s.n > 0 {
			st.BearishAvgNetPct = round2(s.netSum / float64(s.n))
			st.BearishHitRate = round2(float64(s.hits) / float64(s.n) * 100)
		}
		if n.n > 0 {
			st.NeutralAvgNetPct = round2(n.netSum / float64(n.n))
		}
		t := totals[h]
		st.DirectionalN = t.dirN
		if t.dirN > 0 {
			st.DirectionalHit = round2(float64(t.dirHits) / float64(t.dirN) * 100)
		}
		es.Stats = append(es.Stats, st)
	}
	return es
}

func main() {
	feedsFlag := flag.String("feeds", "", "optional comma-separated feed URLs (or name=url)")
	symbol := flag.String("symbol", "ETHUSDT", "symbol for relevant sentiment")
	hours := flag.Int("hours", 24, "sentiment window in hours")
	headlines := flag.Int("headlines", 8, "number of headlines to print")
	asJSON := flag.Bool("json", false, "print JSON summary")
	storePath := flag.String("store", "", "optional JSON file to merge/persist articles")
	study := flag.Bool("study", false, "run causal event study against public klines")
	interval := flag.String("interval", "1h", "kline interval for event study")
	bars := flag.Int("bars", 2000, "klines to fetch for event study")
	klineEndpoint := flag.String("kline-endpoint", "https://api.binance.com", "public kline endpoint")
	horizonsFlag := flag.String("horizons", "1,4,24", "event-study horizons in bars")
	minScore := flag.Float64("min-score", 0.15, "|sentiment| threshold for directional events")
	fee := flag.Float64("fee", 0.001, "per-side fee fraction for event study")
	timeout := flag.Duration("timeout", 30*time.Second, "fetch timeout")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	now := time.Now().UTC()
	feeds := parseFeeds(*feedsFlag)
	arts, feedErrs := news.HTTPFetcher{}.Fetch(ctx, feeds)
	if *storePath != "" {
		existing, err := news.LoadArticles(*storePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "load store:", err)
			os.Exit(1)
		}
		arts = news.MergeArticles(existing, arts)
		if err := news.SaveArticles(*storePath, arts); err != nil {
			fmt.Fprintln(os.Stderr, "save store:", err)
			os.Exit(1)
		}
	}
	if len(arts) == 0 && len(feedErrs) > 0 {
		fmt.Fprintf(os.Stderr, "all feeds failed (%d): %s\n", len(feedErrs), feedErrs[0].Error)
		os.Exit(1)
	}

	sum := news.Summarize(arts, *symbol, *hours, now)
	sum.Errors = feedErrs

	var es *EventStudy
	if *study {
		ks, err := kline.Fetch(*klineEndpoint, *symbol, *interval, *bars)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fetch klines:", err)
			os.Exit(1)
		}
		res := runEventStudy(arts, ks, *symbol, *interval, parseInts(*horizonsFlag), *minScore, *fee, now)
		es = &res
	}

	if *asJSON {
		out := map[string]any{"summary": sum}
		if es != nil {
			out["eventStudy"] = es
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			os.Exit(1)
		}
		return
	}

	fmt.Printf("News summary: symbol=%s window=%dh asOf=%s articles=%d relevant=%d\n",
		*symbol, *hours, now.Format(time.RFC3339), sum.Articles, sum.Relevant)
	fmt.Printf("Sentiment: score=%+.3f (%s) market=%+.3f  bullish=%d bearish=%d neutral=%d\n",
		sum.Score, sum.Label, sum.MarketScore, sum.Bullish, sum.Bearish, sum.Neutral)
	if len(feedErrs) > 0 {
		fmt.Printf("Feed errors (%d): ", len(feedErrs))
		for i, e := range feedErrs {
			if i > 0 {
				fmt.Print("; ")
			}
			fmt.Printf("%s=%s", e.Source, e.Error)
		}
		fmt.Println()
	}
	if len(sum.Events) > 0 {
		fmt.Print("Events:")
		keys := make([]string, 0, len(sum.Events))
		for k := range sum.Events {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf(" %s=%d", k, sum.Events[k])
		}
		fmt.Println()
	}
	if len(sum.Sources) > 0 {
		fmt.Print("Sources:")
		keys := make([]string, 0, len(sum.Sources))
		for k := range sum.Sources {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf(" %s=%d", k, sum.Sources[k])
		}
		fmt.Println()
	}
	fmt.Printf("\nTop headlines (%d):\n", minInt(*headlines, len(sum.Headlines)))
	for i, h := range sum.Headlines {
		if i >= *headlines {
			break
		}
		fmt.Printf("  [%+.2f %-7s] %-13s %s | %s\n", h.Sentiment, h.SentimentLabel, h.Source, h.PublishedAt.Format("01-02 15:04"), truncate(h.Title, 110))
	}
	if es != nil {
		fmt.Printf("\nCausal event study: %s %s bars=%d minScore=%.2f fee=%.4f skipped=%d (live RSS snapshot; small sample)\n",
			es.Symbol, es.Interval, es.Bars, es.MinScore, es.FeeRate, es.Skipped)
		fmt.Printf("%7s %4s | %-22s | %-22s | %s\n", "horizon", "n", "bullish n/avgNet/hit%", "bearish n/avgNet/hit%", "neutral n/avgNet%")
		for _, st := range es.Stats {
			fmt.Printf("%7d %4d | %3d %+8.2f%% %6.1f%% | %3d %+8.2f%% %6.1f%% | %3d %+8.2f%%\n",
				st.Horizon, st.N,
				st.BullishN, st.BullishAvgNetPct, st.BullishHitRate,
				st.BearishN, st.BearishAvgNetPct, st.BearishHitRate,
				st.NeutralN, st.NeutralAvgNetPct)
		}
		fmt.Printf("Directional combined: n=%d hit=%.1f%%\n", func() int {
			if len(es.Stats) > 0 {
				return es.Stats[0].DirectionalN
			}
			return 0
		}(), func() float64 {
			if len(es.Stats) > 0 {
				return es.Stats[0].DirectionalHit
			}
			return 0
		}())
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
