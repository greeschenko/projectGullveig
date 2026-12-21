package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"greeschenko/projectGullveig/internal/chat"
	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/strategy"
)

type recenterStrat struct {
	testStrategy
	recentered float64
}

func (r *recenterStrat) Recenter(_ context.Context, price float64) error {
	r.recentered = price
	return nil
}

func TestRecenterEndpoint(t *testing.T) {
	strat := &recenterStrat{}
	mgr := manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) {
				return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
			}
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return strat, nil },
	)
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/bots", map[string]any{
		"symbol": "ETHUSDT", "strategy": "test", "budgetQuote": 100.0,
		"intervalSeconds": 3600.0, "startPrice": 2000.0,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	id, _ := out["id"].(string)
	resp, out = doJSON(t, http.MethodPost, ts.URL+"/bots/"+id+"/recenter", map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "recentered" {
		t.Fatalf("recenter: %d %v", resp.StatusCode, out)
	}
	if strat.recentered != 2000 {
		t.Fatalf("recentered price = %v, want 2000", strat.recentered)
	}
	resp, _ = doJSON(t, http.MethodPost, ts.URL+"/bots/missing/recenter", map[string]any{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing bot status = %d", resp.StatusCode)
	}
}

func TestExportCSVEndpoints(t *testing.T) {
	srv := New(testMgr(), nil)
	srv.SetTrades(func(string, int) (any, error) {
		return []map[string]any{{"BotID": "bot-1", "Symbol": "ETHUSDT", "Side": "BUY", "Price": 1990.0}}, nil
	})
	srv.SetAudit(func(int) (any, error) {
		return []map[string]any{{"Actor": "system", "Action": "grid.shifted"}}, nil
	})
	srv.SetDecisions(func(int) (any, error) {
		return []map[string]any{{"Action": "start_bot", "Summary": "Start grid"}}, nil
	})
	srv.SetEquityTotals(func(int) (any, error) {
		return []map[string]any{{"Bucket": "2026-12-20T00:00", "NetWorth": 1000.0}}, nil
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	for _, tc := range []struct{ path, want string }{
		{"/export/trades.csv", "BotID,Price,Side,Symbol"},
		{"/export/audit.csv", "Action,Actor"},
		{"/export/decisions.csv", "Action,Summary"},
		{"/export/equity.csv", "Bucket,NetWorth"},
	} {
		resp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), tc.want) {
			t.Fatalf("%s: status=%d body=%q", tc.path, resp.StatusCode, string(body))
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
			t.Fatalf("%s missing attachment header: %q", tc.path, cd)
		}
	}
}

func TestBudgetReportsBaseBalances(t *testing.T) {
	mgr := manager.NewWithBaseAssets(1000, map[string]float64{"ETH": 1.5, "BTC": 0.2},
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc {
			return func(context.Context) (strategy.Market, error) { return strategy.Market{Price: 2000}, nil }
		},
		func(string, strategy.Broker) (strategy.Strategy, error) { return &testStrategy{}, nil },
	)
	srv := New(mgr, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := doJSON(t, http.MethodGet, ts.URL+"/budget", nil)
	rows, _ := out["baseBalances"].([]any)
	if len(rows) != 2 {
		t.Fatalf("baseBalances = %v", out["baseBalances"])
	}
	if rb, _ := out["reservedBases"].(map[string]any); rb == nil {
		t.Fatalf("missing reservedBases: %v", out)
	}
}

type resetChatBackend struct {
	fakeChatBackend
	resetCount int
}

func (r *resetChatBackend) ResetSession(context.Context) (*chat.Session, error) {
	r.resetCount++
	return &chat.Session{ID: "s2"}, nil
}

func TestChatResetEndpoint(t *testing.T) {
	be2 := &resetChatBackend{}
	be2.status = chat.Status{Available: true, SessionID: "s1"}
	srv := New(testMgr(), nil)
	srv.SetChat(chat.NewService(be2))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, out := doJSON(t, http.MethodPost, ts.URL+"/chat/reset", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d out=%v", resp.StatusCode, out)
	}
	if be2.resetCount != 1 {
		t.Fatalf("resetCount = %d", be2.resetCount)
	}
}
