package exchange

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"greeschenko/projectGullveig/internal/config"
)

func fakeBinance(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/ticker/price":
			_, _ = w.Write([]byte(`[{"symbol":"ETHUSDT","price":"123.45"}]`))
		case "/api/v3/ticker/bookTicker":
			_, _ = w.Write([]byte(`[{"symbol":"ETHUSDT","bidPrice":"100.0","askPrice":"100.2","bidQty":"1","askQty":"1"}]`))
		case "/api/v3/exchangeInfo":
			_, _ = w.Write([]byte(`{"symbols":[{"symbol":"ETHUSDT","filters":[{"filterType":"PRICE_FILTER","tickSize":"0.01"},{"filterType":"LOT_SIZE","stepSize":"0.001","minQty":"0.001","maxQty":"1000"},{"filterType":"MIN_NOTIONAL","minNotional":"5"}]}]}`))
		case "/api/v3/klines":
			_, _ = w.Write([]byte(`[[1000,"100","110","90","105","1",1999,"0",0,"0","0","0"]]`))
		case "/api/v3/account":
			_, _ = w.Write([]byte(`{"balances":[{"asset":"ETH","free":"1.5","locked":"0.5"},{"asset":"USDT","free":"1000","locked":"0"}]}`))
		case "/api/v3/openOrders":
			_, _ = w.Write([]byte(`[{"orderId":7,"symbol":"ETHUSDT","price":"100","origQty":"0.01","side":"BUY","type":"LIMIT","status":"NEW"}]`))
		case "/api/v3/order":
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"orderId":123,"symbol":"ETHUSDT","status":"NEW"}`))
			} else {
				_, _ = w.Write([]byte(`{"orderId":123,"symbol":"ETHUSDT","price":"100","origQty":"0.01","side":"BUY","type":"LIMIT","status":"FILLED"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newFakeClient(t *testing.T) *BinanceClient {
	t.Helper()
	srv := fakeBinance(t)
	cfg := &config.Config{}
	cfg.Mode = "testnet"
	cfg.API.Testnet.Key = "k"
	cfg.API.Testnet.Secret = "s"
	cfg.API.Testnet.Endpoint = srv.URL
	c, err := NewBinanceClient(cfg)
	if err != nil {
		t.Fatalf("NewBinanceClient: %v", err)
	}
	return c
}

func TestFakeGetTicker(t *testing.T) {
	c := newFakeClient(t)
	tk, err := c.GetTicker(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Price != 123.45 {
		t.Fatalf("price = %v", tk.Price)
	}
}

func TestFakeGetSymbolFilters(t *testing.T) {
	c := newFakeClient(t)
	f, err := c.GetSymbolFilters(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if f.TickSize != 0.01 || f.StepSize != 0.001 || f.MinNotional != 5 {
		t.Fatalf("filters = %+v", f)
	}
}

func TestFakeGetKlines(t *testing.T) {
	c := newFakeClient(t)
	ks, err := c.GetKlines(context.Background(), "ETHUSDT", "1h", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ks) != 1 {
		t.Fatalf("klines len = %d", len(ks))
	}
	k := ks[0]
	if k.Open != 100 || k.High != 110 || k.Low != 90 || k.Close != 105 || k.Volume != 1 {
		t.Fatalf("kline = %+v", k)
	}
	if !k.OpenTime.Equal(time.UnixMilli(1000)) {
		t.Fatalf("open time = %v", k.OpenTime)
	}
}

func TestFakeGetAccountAndBalance(t *testing.T) {
	c := newFakeClient(t)
	acc, err := c.GetAccount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if acc["ETH"] == nil || acc["ETH"].Free != 1.5 || acc["ETH"].Locked != 0.5 {
		t.Fatalf("ETH balance = %+v", acc["ETH"])
	}
	bal, err := c.GetBalance(context.Background(), "USDT")
	if err != nil {
		t.Fatal(err)
	}
	if bal.Free != 1000 {
		t.Fatalf("USDT free = %v", bal.Free)
	}
}

func TestFakeListOpenOrders(t *testing.T) {
	c := newFakeClient(t)
	orders, err := c.ListOpenOrders(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 1 || orders[0].Price != 100 || orders[0].Side != OrderSideBuy {
		t.Fatalf("open orders = %+v", orders)
	}
}

func TestFakePlaceAndGetOrder(t *testing.T) {
	c := newFakeClient(t)
	placed, err := c.PlaceOrder(context.Background(), Order{
		Symbol: "ETHUSDT", Side: OrderSideBuy, Type: OrderTypeLimit, Price: 100, Quantity: 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.ID != "123" {
		t.Fatalf("order id = %q", placed.ID)
	}

	got, err := c.GetOrder(context.Background(), "123", "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != OrderStatusFilled {
		t.Fatalf("order status = %s", got.Status)
	}
}

func TestFakeGetBestBidAsk(t *testing.T) {
	c := newFakeClient(t)
	bid, ask, err := c.GetBestBidAsk(context.Background(), "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if bid != 100.0 || ask != 100.2 {
		t.Fatalf("bid/ask = %v/%v", bid, ask)
	}
}
