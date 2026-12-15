package news

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Article is a normalized news item. PublishedAt is the source publication
// timestamp in UTC; consumers must only use articles with PublishedAt <= now.
type Article struct {
	Source         string    `json:"source"`
	Title          string    `json:"title"`
	Link           string    `json:"link"`
	PublishedAt    time.Time `json:"publishedAt"`
	Summary        string    `json:"summary,omitempty"`
	Sentiment      float64   `json:"sentiment"`
	SentimentLabel string    `json:"sentimentLabel"`
	Events         []string  `json:"events,omitempty"`
	Symbols        []string  `json:"symbols,omitempty"`
}

// FeedError records a failed feed fetch without failing the whole aggregation.
type FeedError struct {
	Source string `json:"source"`
	URL    string `json:"url"`
	Error  string `json:"error"`
}

// Fetcher retrieves articles from a set of feeds.
type Fetcher interface {
	Fetch(ctx context.Context, feeds []Feed) ([]Article, []FeedError)
}

// HTTPFetcher fetches RSS/Atom feeds over HTTP.
type HTTPFetcher struct {
	Client *http.Client
}

func (h HTTPFetcher) httpClient() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// Fetch downloads all feeds concurrently, tolerating individual failures.
func (h HTTPFetcher) Fetch(ctx context.Context, feeds []Feed) ([]Article, []FeedError) {
	if len(feeds) == 0 {
		feeds = DefaultFeeds
	}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		all     []Article
		feedErs []FeedError
	)
	for _, f := range feeds {
		wg.Add(1)
		go func(feed Feed) {
			defer wg.Done()
			arts, err := h.fetchOne(ctx, feed)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				feedErs = append(feedErs, FeedError{Source: feed.Name, URL: feed.URL, Error: err.Error()})
				return
			}
			all = append(all, arts...)
		}(f)
	}
	wg.Wait()
	all = dedupSort(all)
	return all, feedErs
}

func (h HTTPFetcher) fetchOne(ctx context.Context, feed Feed) ([]Article, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; GullveigResearch/1.0)")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml, */*")
	resp, err := h.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return parseFeed(data, feed.Name)
}

type rssDoc struct {
	Channel struct {
		Title string    `xml:"title"`
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Date        string `xml:"date"`
	Description string `xml:"description"`
	Encoded     string `xml:"encoded"`
}

type atomDoc struct {
	Title   string      `xml:"title"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}

type atomEntry struct {
	Title     string     `xml:"title"`
	Links     []atomLink `xml:"link"`
	Published string     `xml:"published"`
	Updated   string     `xml:"updated"`
	Summary   string     `xml:"summary"`
	Content   string     `xml:"content"`
}

func parseFeed(data []byte, source string) ([]Article, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(data) == 0 {
		return nil, errors.New("empty feed")
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch strings.ToLower(se.Name.Local) {
		case "rss":
			var doc rssDoc
			if err := dec.DecodeElement(&doc, &se); err != nil {
				return nil, err
			}
			if source == "" {
				source = strings.TrimSpace(doc.Channel.Title)
			}
			var out []Article
			for _, it := range doc.Channel.Items {
				link := strings.TrimSpace(it.Link)
				if link == "" && strings.HasPrefix(strings.TrimSpace(it.GUID), "http") {
					link = strings.TrimSpace(it.GUID)
				}
				title := cleanText(it.Title)
				if title == "" {
					continue
				}
				summary := cleanText(it.Description)
				if enc := cleanText(it.Encoded); len(enc) > len(summary) {
					summary = enc
				}
				pub := parseTime(firstNonEmpty(it.PubDate, it.Date))
				a := Article{Source: source, Title: title, Link: link, PublishedAt: pub, Summary: truncate(summary, 400)}
				Enrich(&a)
				out = append(out, a)
			}
			return out, nil
		case "feed":
			var doc atomDoc
			if err := dec.DecodeElement(&doc, &se); err != nil {
				return nil, err
			}
			if source == "" {
				source = cleanText(doc.Title)
			}
			var out []Article
			for _, e := range doc.Entries {
				link := ""
				for _, l := range e.Links {
					if l.Rel == "" || l.Rel == "alternate" {
						link = strings.TrimSpace(l.Href)
						if link != "" {
							break
						}
					}
				}
				title := cleanText(e.Title)
				if title == "" {
					continue
				}
				summary := cleanText(firstNonEmpty(e.Summary, e.Content))
				pub := parseTime(firstNonEmpty(e.Published, e.Updated))
				a := Article{Source: source, Title: title, Link: link, PublishedAt: pub, Summary: truncate(summary, 400)}
				Enrich(&a)
				out = append(out, a)
			}
			return out, nil
		default:
			return nil, fmt.Errorf("unsupported feed root <%s>", se.Name.Local)
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var timeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	"Mon, 2 Jan 2006 15:04:05 -0700",
	"Mon, 2 Jan 2006 15:04:05 MST",
	"Mon Jan 2 15:04:05 2006",
	"Mon Jan 02 15:04:05 -0700 2006",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05-07:00",
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// stripHTML removes tags and unescapes entities, then collapses whitespace.
func stripHTML(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	out := html.UnescapeString(b.String())
	return strings.Join(strings.Fields(out), " ")
}

func cleanText(s string) string {
	// XML decoding already resolves CDATA; escaped HTML may remain.
	s = html.UnescapeString(s)
	s = stripHTML(s)
	return strings.TrimSpace(s)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// NormalizeLink canonicalizes a link for deduplication/merging.
func NormalizeLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	host := strings.ToLower(u.Host)
	if strings.HasPrefix(host, "www.") {
		host = strings.TrimPrefix(host, "www.")
	}
	u.Host = host
	u.Fragment = ""
	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || lk == "fbclid" || lk == "gclid" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

func articleKey(a Article) string {
	if l := NormalizeLink(a.Link); l != "" {
		return l
	}
	return "title:" + strings.ToLower(strings.TrimSpace(a.Title))
}

func dedupSort(arts []Article) []Article {
	seen := map[string]bool{}
	out := make([]Article, 0, len(arts))
	for _, a := range arts {
		k := articleKey(a)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].PublishedAt.Equal(out[j].PublishedAt) {
			return out[i].Title < out[j].Title
		}
		return out[i].PublishedAt.After(out[j].PublishedAt)
	})
	return out
}
