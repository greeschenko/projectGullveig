package news

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Service caches fetched news so repeated MCP/API calls do not hammer RSS feeds.
type Service struct {
	fetcher Fetcher
	feeds   []Feed
	ttl     time.Duration
	now     func() time.Time

	mu        sync.Mutex
	articles  []Article
	feedErrs  []FeedError
	fetchedAt time.Time
}

// NewService creates a service using the default HTTP fetcher.
func NewService(feeds []Feed, ttl time.Duration) *Service {
	return NewServiceWithFetcher(HTTPFetcher{}, feeds, ttl)
}

// NewServiceWithFetcher creates a service with an injected fetcher (tests).
func NewServiceWithFetcher(f Fetcher, feeds []Feed, ttl time.Duration) *Service {
	if len(feeds) == 0 {
		feeds = DefaultFeeds
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Service{fetcher: f, feeds: feeds, ttl: ttl, now: time.Now}
}

// Latest returns cached articles if fresher than ttl, otherwise fetches them.
func (s *Service) Latest(ctx context.Context) ([]Article, []FeedError, error) {
	now := s.now()
	s.mu.Lock()
	if !s.fetchedAt.IsZero() && now.Sub(s.fetchedAt) < s.ttl {
		arts := append([]Article(nil), s.articles...)
		errs := append([]FeedError(nil), s.feedErrs...)
		s.mu.Unlock()
		return arts, errs, nil
	}
	s.mu.Unlock()

	arts, errs := s.fetcher.Fetch(ctx, s.feeds)
	if len(arts) == 0 && len(errs) > 0 {
		return nil, errs, fmt.Errorf("all %d news feeds failed: %s (%s)", len(errs), errs[0].Source, errs[0].Error)
	}
	s.mu.Lock()
	s.articles = arts
	s.feedErrs = errs
	s.fetchedAt = s.now()
	s.mu.Unlock()
	return append([]Article(nil), arts...), append([]FeedError(nil), errs...), nil
}

// Sentiment returns an aggregated sentiment summary for symbol/windowHours.
func (s *Service) Sentiment(ctx context.Context, symbol string, windowHours int) (Summary, error) {
	arts, errs, err := s.Latest(ctx)
	if err != nil {
		return Summary{}, err
	}
	sum := Summarize(arts, symbol, windowHours, s.now())
	sum.Errors = errs
	return sum, nil
}
