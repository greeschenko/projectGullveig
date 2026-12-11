package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
