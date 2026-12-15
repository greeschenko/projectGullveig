package news

import (
	"math"
	"sort"
	"strings"
	"time"
)

// Sentiment labels.
const (
	LabelBullish = "bullish"
	LabelBearish = "bearish"
	LabelNeutral = "neutral"
)

var lexicon = map[string]float64{
	// bullish
	"surge": 1.0, "surges": 1.0, "surged": 1.0, "soar": 1.0, "soars": 1.0, "soared": 1.0,
	"rally": 1.0, "rallies": 1.0, "rallied": 1.0, "rebound": 0.7, "rebounds": 0.7,
	"gain": 0.6, "gains": 0.6, "gained": 0.6, "rise": 0.6, "rises": 0.6, "rose": 0.6,
	"jump": 0.8, "jumps": 0.8, "jumped": 0.8, "climb": 0.6, "climbs": 0.6,
	"bullish": 1.0, "bull": 0.7, "bulls": 0.7, "breakout": 0.8, "breakouts": 0.8,
	"adopt": 0.6, "adopts": 0.7, "adoption": 0.7, "approve": 0.8, "approves": 0.8,
	"approved": 0.8, "approval": 0.7, "partnership": 0.5, "partners": 0.4,
	"inflow": 0.7, "inflows": 0.7, "upgrade": 0.5, "upgrades": 0.5,
	"optimistic": 0.5, "recovery": 0.6, "recovers": 0.6, "accumulate": 0.5,
	"accumulation": 0.5, "all-time": 0.6,
	// bearish
	"crash": -1.2, "crashes": -1.2, "crashed": -1.2, "plunge": -1.2, "plunges": -1.2, "plunged": -1.2,
	"plummet": -1.2, "plummets": -1.2, "plummeted": -1.2, "drop": -0.6, "drops": -0.6, "dropped": -0.6,
	"fall": -0.6, "falls": -0.6, "fell": -0.6, "decline": -0.6, "declines": -0.6, "declined": -0.6,
	"bearish": -1.0, "bear": -0.7, "bears": -0.7, "selloff": -1.0, "sell-off": -1.0, "selloffs": -1.0,
	"hack": -1.3, "hacked": -1.3, "hacker": -1.1, "hackers": -1.1, "exploit": -1.3, "exploited": -1.3, "breach": -1.0,
	"heist": -1.2, "stolen": -1.1, "lawsuit": -0.6, "sue": -0.6, "sued": -0.6, "sues": -0.6,
	"fine": -0.5, "fined": -0.6, "ban": -1.0, "bans": -1.0, "banned": -1.0, "crackdown": -1.0,
	"fraud": -1.0, "scam": -1.0, "liquidation": -0.8, "liquidations": -0.8,
	"slump": -0.8, "slumps": -0.8, "tumble": -0.8, "tumbles": -0.8, "tumbled": -0.8,
	"warns": -0.5, "warning": -0.5, "loss": -0.5, "losses": -0.6,
	"outflow": -0.7, "outflows": -0.7, "dump": -0.9, "dumps": -0.9, "dumped": -0.9,
	"sinks": -0.7, "sank": -0.7, "slide": -0.6, "slides": -0.6, "slid": -0.6,
	"rejects": -0.8, "rejected": -0.8, "reject": -0.8, "rejection": -0.8,
	"weak": -0.4, "demand": 0.0,
}

var phrases = []struct {
	text  string
	score float64
}{
	{"all-time high", 1.0},
	{"all time high", 1.0},
	{"rate cut", 0.6},
	{"rate hike", -0.6},
	{"short squeeze", 0.6},
	{"bull run", 0.9},
	{"bear market", -0.8},
	{"etf approval", 0.9},
	{"etf rejection", -0.9},
}

var negators = map[string]bool{
	"no": true, "not": true, "never": true, "without": true, "denies": true,
	"denied": true, "deny": true, "unlikely": true, "fails": true, "failed": true,
	"fail": true, "rejects": true, "rejected": true, "reject": true,
}

var eventKeywords = map[string][]string{
	"hack":       {"hack", "hacked", "hacker", "exploit", "exploited", "breach", "heist", "stolen", "vulnerability", "vulnerable"},
	"regulation": {"sec", "cftc", "lawsuit", "court", "regulator", "regulators", "regulation", "regulatory", "ban", "bans", "banned", "fine", "fined", "doj"},
	"etf":        {"etf", "etfs", "exchange-traded"},
	"listing":    {"listing", "listings", "list", "lists", "listed", "delist", "delisting", "delists"},
	"macro":      {"fed", "fomc", "inflation", "cpi", "ppi", "tariff", "tariffs", "recession", "payrolls", "powell"},
	"adoption":   {"partnership", "partners", "integrate", "integrates", "integration", "reserve", "treasury", "adoption", "institutional"},
	"upgrade":    {"upgrade", "upgrades", "hard", "fork", "mainnet", "testnet"},
}

var symbolKeywords = map[string][]string{
	"BTC":   {"bitcoin", "btc"},
	"ETH":   {"ethereum", "ether", "eth", "vitalik"},
	"SOL":   {"solana", "sol"},
	"BNB":   {"bnb", "binance"},
	"XRP":   {"xrp", "ripple"},
	"ADA":   {"cardano", "ada"},
	"DOGE":  {"dogecoin", "doge"},
	"USDT":  {"tether", "usdt", "stablecoin", "stablecoins"},
	"LINK":  {"chainlink"},
	"AVAX":  {"avalanche", "avax"},
	"MATIC": {"polygon", "matic"},
	"DOT":   {"polkadot"},
	"LTC":   {"litecoin", "ltc"},
}

func tokenize(s string) []string {
	lower := strings.ToLower(s)
	var b strings.Builder
	for _, r := range lower {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '\'':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Fields(b.String())
}

// ScoreSentiment returns a bounded score in [-1, 1], its label, and a small
// list of detected events. Headline text is weighted more heavily than summary.
func ScoreSentiment(title, summary string) (float64, string, []string, []string) {
	raw := 0.0
	raw += scoreText(title, 2.0, true)
	raw += scoreText(summary, 1.0, false)
	score := math.Tanh(raw / 2.0)
	label := labelFor(score)
	all := strings.ToLower(title + " " + summary)
	events := detectEvents(all)
	symbols := detectSymbols(tokenize(title + " " + summary))
	return round4(score), label, events, symbols
}

func scoreText(text string, weight float64, isTitle bool) float64 {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	lower := strings.ToLower(text)
	// Phrase matches count once; avoid title-only special-casing; weight applies.
	// Word-level scoring handles the rest.
	_ = isTitle
	tokens := tokenize(lower)
	raw := 0.0
	negLeft := 0
	for _, tok := range tokens {
		if negators[tok] {
			negLeft = 4
			continue
		}
		w, ok := lexicon[tok]
		if ok && w != 0 {
			if negLeft > 0 {
				w = -0.75 * w
			}
			raw += w * weight
		}
		if negLeft > 0 {
			negLeft--
		}
	}
	for _, ph := range phrases {
		if strings.Contains(lower, ph.text) {
			raw += ph.score * weight
		}
	}
	return raw
}

func labelFor(score float64) string {
	switch {
	case score >= 0.15:
		return LabelBullish
	case score <= -0.15:
		return LabelBearish
	default:
		return LabelNeutral
	}
}

func detectEvents(lower string) []string {
	tokens := tokenize(lower)
	tokSet := map[string]bool{}
	for _, t := range tokens {
		tokSet[t] = true
	}
	var events []string
	for ev, kws := range eventKeywords {
		for _, kw := range kws {
			if tokSet[kw] || (strings.Contains(kw, "-") && strings.Contains(lower, kw)) {
				events = append(events, ev)
				break
			}
		}
	}
	sort.Strings(events)
	return events
}

func detectSymbols(tokens []string) []string {
	set := map[string]bool{}
	for _, t := range tokens {
		for sym, kws := range symbolKeywords {
			for _, kw := range kws {
				if t == kw {
					set[sym] = true
					break
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Enrich fills Sentiment, SentimentLabel, Events and Symbols on an article.
func Enrich(a *Article) {
	score, label, events, symbols := ScoreSentiment(a.Title, a.Summary)
	a.Sentiment = score
	a.SentimentLabel = label
	a.Events = events
	a.Symbols = symbols
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// BaseSymbol converts "ETHUSDT"/"ETH/USDT"/"eth" to "ETH".
func BaseSymbol(pair string) string {
	s := strings.ToUpper(strings.TrimSpace(pair))
	s = strings.ReplaceAll(s, "/", "")
	s = strings.ReplaceAll(s, "-", "")
	for _, q := range []string{"USDT", "BUSD", "USDC", "FDUSD"} {
		if strings.HasSuffix(s, q) && len(s) > len(q) {
			return strings.TrimSuffix(s, q)
		}
	}
	return s
}

// Headline is a compact article view for MCP/API responses.
type Headline struct {
	Source         string    `json:"source"`
	Title          string    `json:"title"`
	Link           string    `json:"link"`
	PublishedAt    time.Time `json:"publishedAt"`
	Sentiment      float64   `json:"sentiment"`
	SentimentLabel string    `json:"sentimentLabel"`
	Events         []string  `json:"events,omitempty"`
}

// Summary aggregates news sentiment for a symbol and window.
type Summary struct {
	Symbol      string         `json:"symbol"`
	WindowHours int            `json:"windowHours"`
	AsOf        time.Time      `json:"asOf"`
	FetchedAt   time.Time      `json:"fetchedAt"`
	Articles    int            `json:"articles"`
	Relevant    int            `json:"relevant"`
	Score       float64        `json:"score"`
	MarketScore float64        `json:"marketScore"`
	Label       string         `json:"label"`
	Bullish     int            `json:"bullish"`
	Bearish     int            `json:"bearish"`
	Neutral     int            `json:"neutral"`
	Events      map[string]int `json:"events,omitempty"`
	Sources     map[string]int `json:"sources,omitempty"`
	Headlines   []Headline     `json:"headlines,omitempty"`
	Errors      []FeedError    `json:"errors,omitempty"`
}

// Summarize filters articles to the causal window ending at now (publication
// time in [now-window, now]) and computes recency-weighted sentiment. When
// symbol is provided, Score/counts/headlines use only articles mentioning that
// symbol; MarketScore always reflects all articles in the window.
func Summarize(articles []Article, symbol string, windowHours int, now time.Time) Summary {
	if windowHours <= 0 {
		windowHours = 24
	}
	base := BaseSymbol(symbol)
	cutoff := now.Add(-time.Duration(windowHours) * time.Hour)
	sum := Summary{
		Symbol: symbol, WindowHours: windowHours, AsOf: now, FetchedAt: now,
		Events: map[string]int{}, Sources: map[string]int{}, Label: LabelNeutral,
	}
	type scored struct {
		a Article
		w float64
	}
	var allW, allSumW, relW, relSumW float64
	var rel []scored
	for _, a := range articles {
		if a.PublishedAt.IsZero() || a.PublishedAt.After(now) || a.PublishedAt.Before(cutoff) {
			continue
		}
		sum.Articles++
		sum.Sources[a.Source]++
		ageH := now.Sub(a.PublishedAt).Hours()
		w := math.Pow(0.5, ageH/12.0)
		allW += w
		allSumW += w * a.Sentiment
		if base != "" && !containsStr(a.Symbols, base) {
			continue
		}
		relW += w
		relSumW += w * a.Sentiment
		rel = append(rel, scored{a: a, w: w})
		sum.Relevant++
		switch a.SentimentLabel {
		case LabelBullish:
			sum.Bullish++
		case LabelBearish:
			sum.Bearish++
		default:
			sum.Neutral++
		}
		for _, ev := range a.Events {
			sum.Events[ev]++
		}
	}
	if allW > 0 {
		sum.MarketScore = round4(allSumW / allW)
	}
	if relW > 0 {
		sum.Score = round4(relSumW / relW)
		sum.Label = labelFor(sum.Score)
	}
	sort.SliceStable(rel, func(i, j int) bool { return rel[i].a.PublishedAt.After(rel[j].a.PublishedAt) })
	for i, s := range rel {
		if i >= 10 {
			break
		}
		sum.Headlines = append(sum.Headlines, Headline{
			Source: s.a.Source, Title: s.a.Title, Link: s.a.Link,
			PublishedAt: s.a.PublishedAt, Sentiment: s.a.Sentiment,
			SentimentLabel: s.a.SentimentLabel, Events: s.a.Events,
		})
	}
	return sum
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
