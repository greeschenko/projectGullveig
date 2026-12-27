package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/portfolio"
	"greeschenko/projectGullveig/internal/store"
)

func TestPortfolioStatsAndBaselineEndpoints(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	pf := portfolio.NewService()
	pf.SetNow(func() time.Time { return t0.Add(2 * time.Hour) })
	pf.SetMode("testnet")
	pf.SetSaveBaseline(func(portfolio.Baseline) error { return nil })
	pf.SetSaveSnapshot(func(store.PortfolioEquity) error { return nil })
	if _, err := pf.SetBaseline(1000, t0, "manual baseline", "operator"); err != nil {
		t.Fatalf("SetBaseline: %v", err)
	}
	hist := []store.PortfolioEquity{
		{TS: t0, Total: 1000, Quote: 600, BaseValue: 400, Priced: true},
		{TS: t0.Add(time.Hour), Total: 1100, Quote: 600, BaseValue: 500, Priced: true},
		{TS: t0.Add(2 * time.Hour), Total: 1200, Quote: 700, BaseValue: 500, Priced: true},
	}
	pf.SetHistory(func(from, to time.Time, limit, points int) ([]store.PortfolioEquity, error) {
		out := []store.PortfolioEquity{}
		for _, h := range hist {
			if !from.IsZero() && h.TS.Before(from) {
				continue
			}
			if !to.IsZero() && h.TS.After(to) {
				continue
			}
			out = append(out, h)
		}
		return out, nil
	})
	pf.SetTrading(func(from, to time.Time) (portfolio.Trading, error) {
		return portfolio.Trading{Trades: 6, Buys: 3, Sells: 3, Fees: 2.5, RealizedNet: 15}, nil
	})
	if err := pf.Record(portfolio.Snapshot{Time: t0.Add(2 * time.Hour), Total: 1200, Quote: 700, BaseValue: 500, Priced: true}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	srv := New(testMgr(), nil)
	srv.SetPortfolio(pf)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, out := doJSON(t, http.MethodGet, ts.URL+"/portfolio/stats?period=all", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats status = %d %v", resp.StatusCode, out)
	}
	if out["hasBaseline"] != true || out["totalPnl"].(float64) != 200 || out["totalReturnPct"].(float64) != 20 {
		t.Fatalf("stats = %v", out)
	}
	if cur := out["current"].(map[string]any); cur["total"].(float64) != 1200 {
		t.Fatalf("current = %v", cur)
	}
	if bl := out["baseline"].(map[string]any); bl["equity"].(float64) != 1000 || bl["source"] != "manual" {
		t.Fatalf("baseline = %v", bl)
	}
	if tr := out["trading"].(map[string]any); tr["trades"].(float64) != 6 || tr["fees"].(float64) != 2.5 {
		t.Fatalf("trading = %v", tr)
	}
	if pts, _ := out["points"].([]any); len(pts) < 2 {
		t.Fatalf("points = %v", out["points"])
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/portfolio/stats?period=24h", nil)
	if resp.StatusCode != http.StatusOK || out["period"] != "24h" {
		t.Fatalf("24h stats = %d %v", resp.StatusCode, out)
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/portfolio/equity?period=all", nil)
	if resp.StatusCode != http.StatusOK || len(out["points"].([]any)) < 2 {
		t.Fatalf("equity = %d %v", resp.StatusCode, out)
	}

	resp, out = doJSON(t, http.MethodGet, ts.URL+"/portfolio/baseline", nil)
	if resp.StatusCode != http.StatusOK || out["baseline"].(map[string]any)["equity"].(float64) != 1000 {
		t.Fatalf("get baseline = %d %v", resp.StatusCode, out)
	}

	// Manual baseline update.
	resp, out = doJSON(t, http.MethodPut, ts.URL+"/portfolio/baseline", map[string]any{
		"equity": 950.0, "startedAt": t0.Format(time.RFC3339), "note": "remembered",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put baseline = %d %v", resp.StatusCode, out)
	}
	bl := out["baseline"].(map[string]any)
	if bl["equity"].(float64) != 950 || bl["source"] != "manual" || bl["note"] != "remembered" {
		t.Fatalf("updated baseline = %v", bl)
	}
	// Rebase to current recorded snapshot (1200).
	resp, out = doJSON(t, http.MethodPut, ts.URL+"/portfolio/baseline", map[string]any{"rebase": true, "note": "fresh start"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebase = %d %v", resp.StatusCode, out)
	}
	bl = out["baseline"].(map[string]any)
	if bl["equity"].(float64) != 1200 || bl["source"] != "rebase" {
		t.Fatalf("rebased baseline = %v", bl)
	}
	// Invalid baseline payloads.
	if resp, _ = doJSON(t, http.MethodPut, ts.URL+"/portfolio/baseline", map[string]any{"equity": 0.0}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("zero baseline status = %d", resp.StatusCode)
	}
	if resp, _ = doJSON(t, http.MethodPut, ts.URL+"/portfolio/baseline", map[string]any{"equity": 100.0, "startedAt": "bad"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad startedAt status = %d", resp.StatusCode)
	}
	// No service -> 501.
	srv2 := New(testMgr(), nil)
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()
	if resp, _ = doJSON(t, http.MethodGet, ts2.URL+"/portfolio/stats", nil); resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("unconfigured stats status = %d", resp.StatusCode)
	}
}
