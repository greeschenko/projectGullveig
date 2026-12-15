package api

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/news"
	"greeschenko/projectGullveig/internal/strategy"
)

func testMgr() *manager.Manager {
	return manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
}

func oscillatingKlines(n int, base float64) []exchange.Kline {
	out := make([]exchange.Kline, n)
	t0 := time.Unix(1700000000, 0)
	for i := range out {
		p := base + 5*math.Sin(float64(i)*1.5) + 3*math.Cos(float64(i)*0.7)
		out[i] = exchange.Kline{OpenTime: t0.Add(time.Duration(i) * time.Hour), Open: p, High: p + 8, Low: p - 8, Close: p, Volume: 100}
	}
	return out
}

func TestMarketForecastEndpoint(t *testing.T) {
	mgr := testMgr()
	srv := New(mgr, nil)
	srv.SetKlines(func(context.Context, string, string, int) ([]exchange.Kline, error) {
		return oscillatingKlines(120, 1000), nil
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/market/forecast?symbol=ETHUSDT&interval=1h&limit=120&feeRate=0.001&gridSize=20", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, out)
	}
	if out["symbol"] != "ETHUSDT" {
		t.Fatalf("symbol = %v", out["symbol"])
	}
	if out["regime"] == "" || out["regime"] == nil {
		t.Fatalf("missing regime: %v", out)
	}
	if _, ok := out["gridViable"].(bool); !ok {
		t.Fatalf("missing gridViable: %v", out)
	}
	if out["suggestedPriceRange"] == nil || out["reason"] == "" {
		t.Fatalf("missing fields: %v", out)
	}

	// missing symbol -> 400
	resp, _ = doJSON(t, http.MethodGet, ts.URL+"/market/forecast", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestNewsSentimentEndpoint(t *testing.T) {
	mgr := testMgr()
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Not configured -> 501.
	resp, _ := doJSON(t, http.MethodGet, ts.URL+"/news/sentiment?symbol=ETHUSDT", nil)
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("expected 501, got %d", resp.StatusCode)
	}

	// Attach a fake source via a new server.
	srv2 := New(mgr, nil)
	srv2.SetNews(func(_ context.Context, symbol string, hours int) (news.Summary, error) {
		return news.Summary{Symbol: symbol, WindowHours: hours, Score: 0.42, Label: news.LabelBullish, Relevant: 1}, nil
	})
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()
	resp, out := doJSON(t, http.MethodGet, ts2.URL+"/news/sentiment?symbol=ETHUSDT&windowHours=12", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, out)
	}
	if out["symbol"] != "ETHUSDT" || out["windowHours"] != float64(12) || out["score"] != 0.42 {
		t.Fatalf("unexpected summary: %v", out)
	}
}
