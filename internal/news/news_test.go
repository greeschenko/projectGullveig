package news

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

const rssFixture = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
<title>Test Feed</title>
<item>
  <title>Bitcoin surges to record high as ETF approval fuels rally</title>
  <link>https://example.com/btc-rally?utm_source=x</link>
  <pubDate>Mon, 15 Dec 2026 12:00:00 +0000</pubDate>
  <description>&lt;p&gt;Bitcoin &lt;b&gt;gains&lt;/b&gt; strongly.&lt;/p&gt;</description>
</item>
<item>
  <title>Ethereum exchange hacked, $100M stolen in exploit</title>
  <link>https://example.com/eth-hack</link>
  <pubDate>Mon, 15 Dec 2026 13:00:00 GMT</pubDate>
  <description>Hackers exploit vulnerability; ETH falls.</description>
</item>
<item>
  <title>Solana launches developer update</title>
  <link>https://example.com/sol-update</link>
  <pubDate>Mon, 15 Dec 2026 14:00:00 +0000</pubDate>
  <description>SOL network upgrade goes live.</description>
</item>
</channel></rss>`

const atomFixture = `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
<entry>
  <title>Cardano price slides amid weak demand</title>
  <link rel="alternate" href="https://atom.example/ada"/>
  <published>2026-12-15T11:30:00Z</published>
  <summary>ADA losses continue.</summary>
</entry>
</feed>`

func TestParseRSSFeed(t *testing.T) {
	arts, err := parseFeed([]byte(rssFixture), "Test")
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 3 {
		t.Fatalf("got %d articles, want 3", len(arts))
	}
	if arts[0].Title == "" || arts[0].Source != "Test" {
		t.Fatalf("bad article: %+v", arts[0])
	}
	if arts[0].PublishedAt.UTC() != time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("published = %v", arts[0].PublishedAt)
	}
	if arts[0].SentimentLabel != LabelBullish || arts[0].Sentiment <= 0.15 {
		t.Fatalf("btc article should be bullish: %+v", arts[0])
	}
	if arts[1].SentimentLabel != LabelBearish || arts[1].Sentiment >= -0.15 {
		t.Fatalf("hack article should be bearish: %+v", arts[1])
	}
	if len(arts[1].Events) == 0 || arts[1].Events[0] != "hack" {
		t.Fatalf("expected hack event, got %v", arts[1].Events)
	}
	if !containsStr(arts[1].Symbols, "ETH") {
		t.Fatalf("expected ETH symbol, got %v", arts[1].Symbols)
	}
	if arts[0].Summary != "Bitcoin gains strongly." {
		t.Fatalf("summary = %q", arts[0].Summary)
	}
}

func TestParseAtomFeed(t *testing.T) {
	arts, err := parseFeed([]byte(atomFixture), "AtomTest")
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 || arts[0].Link != "https://atom.example/ada" {
		t.Fatalf("bad atom parse: %+v", arts)
	}
	if arts[0].PublishedAt.UTC() != time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC) {
		t.Fatalf("published = %v", arts[0].PublishedAt)
	}
	if !containsStr(arts[0].Symbols, "ADA") || arts[0].SentimentLabel != LabelBearish {
		t.Fatalf("atom article: %+v", arts[0])
	}
}

func TestSentimentNegation(t *testing.T) {
	pos, _, _, _ := ScoreSentiment("SEC approves spot ETF", "")
	neg, _, _, _ := ScoreSentiment("SEC rejects spot ETF approval", "")
	if pos <= 0.15 {
		t.Fatalf("expected positive, got %v", pos)
	}
	if neg >= pos {
		t.Fatalf("rejected article (%v) should be less positive than approved (%v)", neg, pos)
	}
	neut, label, _, _ := ScoreSentiment("Company publishes quarterly report", "")
	if label != LabelNeutral || math.Abs(neut) > 0.1 {
		t.Fatalf("neutral text scored %v %s", neut, label)
	}
}

func TestSummarizeCausalWindowAndRecency(t *testing.T) {
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	arts, _ := parseFeed([]byte(rssFixture), "Test")
	// Add a future article that must be ignored (causality).
	arts = append(arts, Article{
		Source: "F", Title: "Bitcoin future crash", Link: "https://example.com/future",
		PublishedAt: now.Add(time.Hour), Sentiment: -1, SentimentLabel: LabelBearish, Symbols: []string{"BTC"},
	})
	sum := Summarize(arts, "BTCUSDT", 24, now)
	if sum.Articles != 3 {
		t.Fatalf("window articles = %d, want 3 (future excluded)", sum.Articles)
	}
	if sum.Relevant != 1 || sum.Bullish != 1 {
		t.Fatalf("BTC relevant counts wrong: %+v", sum)
	}
	if sum.Score <= 0.15 || sum.Label != LabelBullish {
		t.Fatalf("BTC score = %v %s", sum.Score, sum.Label)
	}
	if len(sum.Headlines) != 1 || sum.Headlines[0].Link != "https://example.com/btc-rally?utm_source=x" {
		t.Fatalf("headlines = %+v", sum.Headlines)
	}

	// Very old article outside window is excluded.
	old := Article{Source: "Old", Title: "Bitcoin old news", Link: "https://example.com/old",
		PublishedAt: now.Add(-48 * time.Hour), Sentiment: 1, SentimentLabel: LabelBullish, Symbols: []string{"BTC"}}
	if s2 := Summarize([]Article{old}, "BTC", 24, now); s2.Articles != 0 {
		t.Fatalf("old article should be excluded: %+v", s2)
	}
}

type fakeFetcher struct {
	calls int
	arts  []Article
	errs  []FeedError
}

func (f *fakeFetcher) Fetch(context.Context, []Feed) ([]Article, []FeedError) {
	f.calls++
	return f.arts, f.errs
}

func TestServiceCachesAndHandlesErrors(t *testing.T) {
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	ff := &fakeFetcher{arts: []Article{{
		Source: "X", Title: "Bitcoin gains", Link: "https://x/1", PublishedAt: now.Add(-time.Hour),
		Sentiment: 0.5, SentimentLabel: LabelBullish, Symbols: []string{"BTC"},
	}}}
	svc := NewServiceWithFetcher(ff, nil, time.Minute)
	svc.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		sum, err := svc.Sentiment(context.Background(), "BTCUSDT", 24)
		if err != nil {
			t.Fatal(err)
		}
		if sum.Relevant != 1 || sum.Label != LabelBullish {
			t.Fatalf("summary = %+v", sum)
		}
	}
	if ff.calls != 1 {
		t.Fatalf("fetcher calls = %d, want 1 (cached)", ff.calls)
	}
	// Advance past TTL -> refetch.
	now = now.Add(2 * time.Minute)
	if _, err := svc.Sentiment(context.Background(), "BTCUSDT", 24); err != nil {
		t.Fatal(err)
	}
	if ff.calls != 2 {
		t.Fatalf("fetcher calls = %d, want 2 after ttl", ff.calls)
	}

	bad := NewServiceWithFetcher(&fakeFetcher{errs: []FeedError{{Source: "bad", URL: "u", Error: "boom"}}}, nil, time.Minute)
	if _, err := bad.Sentiment(context.Background(), "BTC", 24); err == nil {
		t.Fatal("expected error when all feeds fail")
	}
}

func TestStoreMergeAndPersistence(t *testing.T) {
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	a := Article{Source: "A", Title: "Bitcoin gains", Link: "https://x/1?utm_source=a", PublishedAt: now, Sentiment: 0.4, SentimentLabel: LabelBullish}
	b := Article{Source: "A", Title: "Bitcoin gains (updated)", Link: "https://x/1/", PublishedAt: now.Add(time.Minute), Sentiment: 0.6, SentimentLabel: LabelBullish}
	merged := MergeArticles([]Article{a}, []Article{b})
	if len(merged) != 1 || merged[0].Sentiment != 0.6 {
		t.Fatalf("merge failed: %+v", merged)
	}
	path := filepath.Join(t.TempDir(), "news.json")
	if err := SaveArticles(path, merged); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadArticles(path)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("load failed: %v %+v", err, loaded)
	}
}

func TestNormalizeLinkAndBaseSymbol(t *testing.T) {
	if got := NormalizeLink("https://www.Example.com/news/?utm_medium=x&id=2#frag"); got != "https://example.com/news?id=2" {
		t.Fatalf("normalize = %q", got)
	}
	if BaseSymbol("ethusdt") != "ETH" || BaseSymbol("ETH/USDT") != "ETH" || BaseSymbol("BTC") != "BTC" {
		t.Fatal("BaseSymbol failed")
	}
}
