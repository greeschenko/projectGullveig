package strategy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

type mockOrder struct {
	side  exchange.OrderSide
	price float64
	qty   float64
}

type mockBroker struct {
	next     int
	orders   map[string]mockOrder
	canceled map[string]bool
	filters  exchange.SymbolFilters
	failNext bool
}

func newMockBroker() *mockBroker {
	return &mockBroker{
		orders:   make(map[string]mockOrder),
		canceled: make(map[string]bool),
		filters:  exchange.SymbolFilters{TickSize: 0.01, StepSize: 0.00001, MinNotional: 5},
	}
}

func (m *mockBroker) PlaceLimit(_ context.Context, side exchange.OrderSide, price, qty float64) (string, error) {
	if m.failNext {
		m.failNext = false
		return "", errors.New("mock place failure")
	}
	m.next++
	id := fmt.Sprintf("o%d", m.next)
	m.orders[id] = mockOrder{side: side, price: price, qty: qty}
	return id, nil
}

func (m *mockBroker) Cancel(_ context.Context, orderID string) error {
	m.canceled[orderID] = true
	delete(m.orders, orderID)
	return nil
}

func (m *mockBroker) Filters() exchange.SymbolFilters { return m.filters }

func (m *mockBroker) countSide(side exchange.OrderSide) int {
	n := 0
	for _, o := range m.orders {
		if o.side == side {
			n++
		}
	}
	return n
}

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func gridParams(rangeV float64, size int, amount float64) map[string]any {
	return map[string]any{
		"priceRange":  rangeV,
		"gridSize":    float64(size),
		"tradeAmount": amount,
	}
}

func TestGridInitPlacesOrders(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)

	m := Market{Symbol: "ETHUSDT", Price: 2000}
	if err := g.Init(context.Background(), m, gridParams(200, 4, 0.01), l); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// levels: 1900,1950,2000 (BUY) + 2050,2100 (SELL)
	if got := br.countSide(exchange.OrderSideBuy); got != 3 {
		t.Errorf("buy orders = %d, want 3", got)
	}
	if got := br.countSide(exchange.OrderSideSell); got != 2 {
		t.Errorf("sell orders = %d, want 2", got)
	}
	// locked quote = (1900+1950+2000)*0.01 = 58.5
	if !approx(l.QuoteLocked(), 58.5) {
		t.Errorf("QuoteLocked = %v, want 58.5", l.QuoteLocked())
	}
	// locked base = 2 * 0.01
	if !approx(l.BaseLocked(), 0.02) {
		t.Errorf("BaseLocked = %v, want 0.02", l.BaseLocked())
	}
}

func TestGridInitInsufficientQuote(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(0, 1, 2000) // no quote -> buy lock fails
	g := NewGrid(br)
	if err := g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l); err == nil {
		t.Fatal("expected error due to insufficient quote")
	}
}

func TestGridInitInsufficientBase(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 0, 2000) // no base -> sell lock fails
	g := NewGrid(br)
	if err := g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l); err == nil {
		t.Fatal("expected error due to insufficient base")
	}
}

func findOrder(t *testing.T, g *Grid, side exchange.OrderSide, price float64) OrderView {
	t.Helper()
	for _, o := range g.State().([]OrderView) {
		if o.Side == side && approx(o.Price, price) {
			return o
		}
	}
	t.Fatalf("order %s @ %v not found", side, price)
	return OrderView{}
}

func TestGridOnFillBuyPlacesAdjacentExit(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	buy := findOrder(t, g, exchange.OrderSideBuy, 1900)
	beforeQuoteLocked := l.QuoteLocked()
	beforeBaseTotal := l.BaseFree() + l.BaseLocked()
	beforeBuys := br.countSide(exchange.OrderSideBuy)
	beforeSells := br.countSide(exchange.OrderSideSell)
	delete(br.orders, buy.ID) // simulate exchange removing the filled order

	if err := g.OnFill(context.Background(), Fill{OrderID: buy.ID, Side: exchange.OrderSideBuy, Price: 1900, Qty: 0.01}); err != nil {
		t.Fatalf("OnFill failed: %v", err)
	}

	// buy consumes its locked quote and adds 0.01 base. Adjacent targets (sell
	// @1950, buy @1850) are occupied/out-of-bounds, so no new order is placed.
	if !approx(l.QuoteLocked(), beforeQuoteLocked-19) {
		t.Errorf("QuoteLocked = %v, want %v", l.QuoteLocked(), beforeQuoteLocked-19)
	}
	if !approx(l.BaseFree()+l.BaseLocked(), beforeBaseTotal+0.01) {
		t.Errorf("total base = %v, want %v", l.BaseFree()+l.BaseLocked(), beforeBaseTotal+0.01)
	}
	if got := br.countSide(exchange.OrderSideBuy); got != beforeBuys-1 {
		t.Errorf("buy orders = %d, want %d (filled removed)", got, beforeBuys-1)
	}
	if got := br.countSide(exchange.OrderSideSell); got != beforeSells {
		t.Errorf("sell orders = %d, want %d (unchanged)", got, beforeSells)
	}
}

func TestGridOnFillSellRealizesProfit(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000) // cost basis = 1*2000 = 2000
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	sell := findOrder(t, g, exchange.OrderSideSell, 2050)
	delete(br.orders, sell.ID) // simulate exchange removing the filled order
	if err := g.OnFill(context.Background(), Fill{OrderID: sell.ID, Side: exchange.OrderSideSell, Price: 2050, Qty: 0.01}); err != nil {
		t.Fatalf("OnFill failed: %v", err)
	}

	// realized = 2050*0.01 - 2000*0.01 = 0.5
	if !approx(l.Realized(), 0.5) {
		t.Errorf("Realized = %v, want 0.5", l.Realized())
	}
	// adjacent targets (buy @2000, sell @2100) are occupied -> no new orders;
	// the filled sell is gone, so sell count decreases by one.
	if got := br.countSide(exchange.OrderSideBuy); got != 3 {
		t.Errorf("buy orders = %d, want 3 (unchanged)", got)
	}
	if got := br.countSide(exchange.OrderSideSell); got != 1 {
		t.Errorf("sell orders = %d, want 1 (filled removed)", got)
	}
}

func TestGridOnFillUnknownIgnored(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	if err := g.OnFill(context.Background(), Fill{OrderID: "unknown"}); err != nil {
		t.Fatalf("unknown fill should be ignored, got %v", err)
	}
}

func TestGridOnCancelReleasesFunds(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	qBefore := l.QuoteLocked()
	bBefore := l.BaseLocked()

	buy := findOrder(t, g, exchange.OrderSideBuy, 1900)
	sell := findOrder(t, g, exchange.OrderSideSell, 2050)

	g.OnCancel(context.Background(), buy.ID)
	g.OnCancel(context.Background(), sell.ID)

	if !approx(l.QuoteLocked(), qBefore-19) {
		t.Errorf("QuoteLocked = %v, want %v", l.QuoteLocked(), qBefore-19)
	}
	if !approx(l.BaseLocked(), bBefore-0.01) {
		t.Errorf("BaseLocked = %v, want %v", l.BaseLocked(), bBefore-0.01)
	}
	// cancelling again is a no-op
	g.OnCancel(context.Background(), buy.ID)
}

func TestGridOnTickNoop(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)
	if err := g.OnTick(context.Background(), Market{Price: 2100}); err != nil {
		t.Fatalf("OnTick failed: %v", err)
	}
}

func TestParseGridParams(t *testing.T) {
	p, err := parseGridParams(map[string]any{
		"priceRange":  200.0,
		"gridSize":    4,
		"tradeAmount": 0.01,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.PriceRange != 200 || p.GridSize != 4 || p.TradeAmount != 0.01 {
		t.Errorf("unexpected params: %+v", p)
	}

	if _, err := parseGridParams(map[string]any{"priceRange": 0.0, "gridSize": 4, "tradeAmount": 0.01}); err == nil {
		t.Error("expected error for zero priceRange")
	}
	if _, err := parseGridParams(map[string]any{}); err == nil {
		t.Error("expected error for missing params")
	}
}

func TestGridCancelAll(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	if err := g.CancelAll(context.Background()); err != nil {
		t.Fatalf("CancelAll failed: %v", err)
	}
	if len(br.orders) != 0 {
		t.Errorf("broker still has %d orders", len(br.orders))
	}
	if !approx(l.QuoteLocked(), 0) || !approx(l.BaseLocked(), 0) {
		t.Errorf("funds not released: quote=%v base=%v", l.QuoteLocked(), l.BaseLocked())
	}
	if got := len(g.State().([]OrderView)); got != 0 {
		t.Errorf("grid still tracks %d orders", got)
	}
}

func TestGridStoppedAfterCancelAll(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	buy := findOrder(t, g, exchange.OrderSideBuy, 1900)
	if err := g.CancelAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A late fill arriving after cancel must be ignored (no counter order).
	if err := g.OnFill(context.Background(), Fill{OrderID: buy.ID, Side: exchange.OrderSideBuy, Price: 1900, Qty: 0.01}); err != nil {
		t.Fatal(err)
	}
	if len(br.orders) != 0 {
		t.Fatalf("grid placed %d orders after stop", len(br.orders))
	}
}

func TestGridOscillationCapturesStep(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	// buy lower, then sell higher -> positive realized PnL (captures ~one step)
	buy := findOrder(t, g, exchange.OrderSideBuy, 1950)
	delete(br.orders, buy.ID)
	if err := g.OnFill(context.Background(), Fill{OrderID: buy.ID, Side: exchange.OrderSideBuy, Price: 1950, Qty: 0.01}); err != nil {
		t.Fatal(err)
	}
	sell := findOrder(t, g, exchange.OrderSideSell, 2050)
	delete(br.orders, sell.ID) // simulate exchange removing the filled order
	if err := g.OnFill(context.Background(), Fill{OrderID: sell.ID, Side: exchange.OrderSideSell, Price: 2050, Qty: 0.01}); err != nil {
		t.Fatal(err)
	}
	if l.Realized() <= 0 {
		t.Fatalf("expected positive realized from oscillation, got %v", l.Realized())
	}
}

func TestGridOnFillPlacesAdjacentExitWhenFree(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	_ = g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)

	// free the 1950 level so the adjacent sell target is available
	lvl := findOrder(t, g, exchange.OrderSideBuy, 1950)
	delete(g.orders, lvl.ID)
	delete(br.orders, lvl.ID)

	buy := findOrder(t, g, exchange.OrderSideBuy, 1900)
	delete(br.orders, buy.ID)
	if err := g.OnFill(context.Background(), Fill{OrderID: buy.ID, Side: exchange.OrderSideBuy, Price: 1900, Qty: 0.01}); err != nil {
		t.Fatal(err)
	}

	// a SELL exit must now rest at 1900+step = 1950
	findOrder(t, g, exchange.OrderSideSell, 1950)
}
