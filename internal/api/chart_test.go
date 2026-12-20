package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/store"
)

func TestChartDataEndpoint(t *testing.T) {
	mgr := testMgr()
	now := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)
	srv := New(mgr, nil)
	srv.SetKlines(func(context.Context, string, string, int) ([]exchange.Kline, error) {
		return []exchange.Kline{
			{OpenTime: now, Open: 100, High: 102, Low: 99, Close: 101, Volume: 5},
			{OpenTime: now.Add(time.Hour), Open: 101, High: 104, Low: 100, Close: 103, Volume: 6},
		}, nil
	})
	srv.SetTrades(func(string, int) (any, error) {
		return []store.TradeRecord{
			{BotID: "bot-1", Symbol: "ETHUSDT", Side: "BUY", Price: 100, Qty: 0.1, TS: now},
			{BotID: "bot-1", Symbol: "BTCUSDT", Side: "SELL", Price: 40000, Qty: 0.01, TS: now},
		}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/chart-data?symbol=ETHUSDT&interval=1h&limit=20", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", resp.StatusCode, out)
	}
	if out["symbol"] != "ETHUSDT" || out["interval"] != "1h" {
		t.Fatalf("meta = %v", out)
	}
	ks, _ := out["klines"].([]any)
	if len(ks) != 2 {
		t.Fatalf("klines = %v", out["klines"])
	}
	trades, _ := out["trades"].([]any)
	if len(trades) != 1 {
		t.Fatalf("trades should be filtered to ETHUSDT: %v", out["trades"])
	}
	side := trades[0].(map[string]any)["side"]
	if side != "BUY" {
		t.Fatalf("trade side = %v", side)
	}
	// missing symbol -> 400
	resp, _ = doJSON(t, http.MethodGet, ts.URL+"/chart-data", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing symbol status = %d", resp.StatusCode)
	}
}
