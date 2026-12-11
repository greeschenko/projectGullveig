package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"greeschenko/projectGullveig/internal/core"
	"greeschenko/projectGullveig/internal/events"
	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/manager"
	"greeschenko/projectGullveig/internal/strategy"
	"greeschenko/projectGullveig/internal/wallet"
)

type noopBroker struct{}

func (noopBroker) PlaceLimit(context.Context, exchange.OrderSide, float64, float64) (string, error) {
	return "noop", nil
}
func (noopBroker) Cancel(context.Context, string) error { return nil }
func (noopBroker) Filters() exchange.SymbolFilters      { return exchange.SymbolFilters{} }

type testStrategy struct{}

func (testStrategy) Name() string { return "test" }
func (testStrategy) Init(context.Context, strategy.Market, map[string]any, *wallet.Ledger) error {
	return nil
}
func (testStrategy) OnTick(context.Context, strategy.Market) error { return nil }
func (testStrategy) OnFill(context.Context, strategy.Fill) error   { return nil }
func (testStrategy) State() any                                    { return nil }

func fixedMarket(context.Context) (strategy.Market, error) {
	return strategy.Market{Symbol: "ETHUSDT", Price: 2000}, nil
}

func newTestManager() *manager.Manager {
	return manager.New(1000, 10,
		func(string) strategy.Broker { return noopBroker{} },
		func(string) core.MarketFunc { return fixedMarket },
		func(string, strategy.Broker) (strategy.Strategy, error) { return testStrategy{}, nil },
	)
}

func newTestServer(t *testing.T) (*httptest.Server, *manager.Manager, *events.Bus) {
	t.Helper()
	mgr := newTestManager()
	bus := events.NewBus(50)
	srv := New(mgr, bus)
	mux := http.NewServeMux()
	srv.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Hub().Close(); ts.Close() })
	return ts, mgr, bus
}

func TestDashboardEmpty(t *testing.T) {
	ts, _, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "Gullveig") {
		t.Fatal("dashboard should contain title")
	}
}

func TestDashboardListsBot(t *testing.T) {
	ts, mgr, _ := newTestServer(t)
	if _, err := mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100,
		Interval: time.Hour, StartPrice: 2000,
	}); err != nil {
		t.Fatal(err)
	}

	resp, _ := http.Get(ts.URL + "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "ETHUSDT") {
		t.Fatal("dashboard should list the bot's symbol")
	}
}

func TestUIFragmentStartAndStop(t *testing.T) {
	ts, _, _ := newTestServer(t)

	form := url.Values{
		"symbol": {"ETHUSDT"}, "strategy": {"test"}, "startPrice": {"2000"},
		"budgetQuote": {"500"}, "budgetBase": {"0.1"},
		"priceRange": {"200"}, "gridSize": {"4"}, "tradeAmount": {"0.01"},
	}
	resp, err := http.PostForm(ts.URL+"/ui/bots", form)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start fragment status = %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "bots-table") || !strings.Contains(string(body), "ETHUSDT") {
		t.Fatalf("expected bots table fragment with bot, got: %s", body)
	}

	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/ui/bots/bot-1", nil)
	dresp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	dbody, _ := io.ReadAll(dresp.Body)
	dresp.Body.Close()
	if dresp.StatusCode != http.StatusOK {
		t.Fatalf("stop fragment status = %d", dresp.StatusCode)
	}
	if !strings.Contains(string(dbody), "No bots running") {
		t.Fatalf("expected empty table after stop, got: %s", dbody)
	}
}

func TestUIStartValidationError(t *testing.T) {
	ts, _, _ := newTestServer(t)
	resp, err := http.PostForm(ts.URL+"/ui/bots", url.Values{
		"symbol": {""}, "strategy": {"test"}, "startPrice": {"2000"},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "error") {
		t.Fatalf("expected error in fragment, got: %s", body)
	}
}

func TestUIEmergencyStop(t *testing.T) {
	ts, mgr, _ := newTestServer(t)
	if _, err := mgr.Start(context.Background(), manager.StartRequest{
		Symbol: "ETHUSDT", Strategy: "test", BudgetQuote: 100, Interval: time.Hour, StartPrice: 2000,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.PostForm(ts.URL+"/ui/emergency-stop", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if len(mgr.List()) != 0 {
		t.Fatal("emergency stop should stop all bots")
	}
	if !strings.Contains(string(body), "No bots running") {
		t.Fatalf("expected empty table, got: %s", body)
	}
}

func TestDashboardHasChart(t *testing.T) {
	ts, _, _ := newTestServer(t)
	resp, _ := http.Get(ts.URL + "/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "uplot") || !strings.Contains(string(body), `id="chart"`) {
		t.Fatal("dashboard should include uPlot chart container")
	}
}

func TestWebSocketStreamsEvents(t *testing.T) {
	ts, _, bus := newTestServer(t)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	// Give the handler a moment to subscribe.
	time.Sleep(50 * time.Millisecond)
	bus.Publish(events.Event{Type: "bot.started", Data: map[string]any{"id": "bot-1"}})

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		var e events.Event
		if err := json.Unmarshal(data, &e); err != nil {
			continue
		}
		if e.Type == "bot.started" {
			if e.Data["id"] != "bot-1" {
				t.Errorf("unexpected data: %v", e.Data)
			}
			return
		}
	}
}

func TestAssetsServed(t *testing.T) {
	ts, _, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/assets/htmx.min.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("asset status = %d", resp.StatusCode)
	}
}
