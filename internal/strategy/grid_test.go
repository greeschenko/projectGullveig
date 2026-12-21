package strategy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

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

func gridOrders(g *Grid) []OrderView {
	st, _ := g.State().(map[string]any)
	if st == nil {
		return nil
	}
	orders, _ := st["orders"].([]OrderView)
	return orders
}

func findOrder(t *testing.T, g *Grid, side exchange.OrderSide, price float64) OrderView {
	t.Helper()
	for _, o := range gridOrders(g) {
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
	if got := len(gridOrders(g)); got != 0 {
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

func gridParamsProtected(rangeV float64, size int, amount float64, extra map[string]any) map[string]any {
	p := gridParams(rangeV, size, amount)
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestGridOnTickRecentersOnPriceMove(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	params := gridParamsProtected(200, 4, 0.01, map[string]any{
		"maxLoss": 0.0, "maxLossPct": 0.0, "shiftThresholdMultiplier": 3.0,
	})
	if err := g.Init(context.Background(), Market{Price: 2000, Time: start}, params, l); err != nil {
		t.Fatal(err)
	}
	totalQuoteBefore := l.QuoteFree() + l.QuoteLocked()
	totalBaseBefore := l.BaseFree() + l.BaseLocked()
	oldOrders := len(br.orders)

	// |2700 - 2000| = 700 > 3*200 -> recenter.
	if err := g.OnTick(context.Background(), Market{Price: 2700, Time: start.Add(time.Minute)}); err != nil {
		t.Fatalf("OnTick failed: %v", err)
	}
	st := g.State().(map[string]any)
	if !approx(st["center"].(float64), 2700) {
		t.Fatalf("center = %v, want 2700", st["center"])
	}
	if st["shiftsUsed"].(int) != 1 {
		t.Fatalf("shiftsUsed = %v, want 1", st["shiftsUsed"])
	}
	if got := len(gridOrders(g)); got != oldOrders {
		t.Fatalf("orders after recenter = %d, want %d", got, oldOrders)
	}
	// The new ladder is centered at the new price.
	findOrder(t, g, exchange.OrderSideBuy, 2700)
	findOrder(t, g, exchange.OrderSideBuy, 2600)
	findOrder(t, g, exchange.OrderSideSell, 2800)
	// Ledger balances are preserved and fully accounted for by the new orders.
	if !approx(l.QuoteFree()+l.QuoteLocked(), totalQuoteBefore) {
		t.Errorf("quote total changed: %v -> %v", totalQuoteBefore, l.QuoteFree()+l.QuoteLocked())
	}
	if !approx(l.BaseFree()+l.BaseLocked(), totalBaseBefore) {
		t.Errorf("base total changed: %v -> %v", totalBaseBefore, l.BaseFree()+l.BaseLocked())
	}
	// levels: 2600, 2650, 2700 BUY; 2750, 2800 SELL.
	if !approx(l.QuoteLocked(), (2600+2650+2700)*0.01) {
		t.Errorf("quote locked = %v, want %v", l.QuoteLocked(), (2600+2650+2700)*0.01)
	}
	if !approx(l.BaseLocked(), 0.02) {
		t.Errorf("base locked = %v, want 0.02", l.BaseLocked())
	}
	events := g.DrainEvents()
	if len(events) != 1 || events[0].Type != "grid.shifted" || events[0].Reason != "price_move" {
		t.Fatalf("events = %+v", events)
	}
	if d := g.Describe(); !contains(d, "Shifts: 1/") {
		t.Fatalf("describe missing shifts: %q", d)
	}
}

func TestGridProtectionMaxLossCooldownPauseAndResume(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	t0 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	params := gridParamsProtected(200, 4, 0.01, map[string]any{
		"maxLoss": 100.0, "maxLossPct": 0.0, "maxShifts": 2.0, "minShiftInterval": 60.0,
		"shiftThresholdMultiplier": 0.0, "priceChangeThreshold": 0.02,
		"pauseDuration": 600.0,
	})
	if err := g.Init(context.Background(), Market{Price: 2000, Time: t0}, params, l); err != nil {
		t.Fatal(err)
	}
	// Price falls -> loss > maxLoss -> shift #1 at t0.
	if err := g.OnTick(context.Background(), Market{Price: 1500, Time: t0}); err != nil {
		t.Fatal(err)
	}
	st := g.State().(map[string]any)
	if st["shiftsUsed"].(int) != 1 || st["paused"].(bool) {
		t.Fatalf("after first shift: %+v", st)
	}
	if !approx(st["center"].(float64), 1500) {
		t.Fatalf("center = %v, want 1500", st["center"])
	}
	// Further drop while cooldown is active: must wait, no shift.
	if err := g.OnTick(context.Background(), Market{Price: 1390, Time: t0.Add(10 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	st = g.State().(map[string]any)
	if st["shiftsUsed"].(int) != 1 || !approx(st["center"].(float64), 1500) {
		t.Fatalf("cooldown should block shift: %+v", st)
	}
	// After cooldown -> shift #2.
	if err := g.OnTick(context.Background(), Market{Price: 1390, Time: t0.Add(61 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	st = g.State().(map[string]any)
	if st["shiftsUsed"].(int) != 2 || !approx(st["center"].(float64), 1390) {
		t.Fatalf("after second shift: %+v", st)
	}
	// Another loss with shift budget exhausted -> pause and cancel orders.
	if err := g.OnTick(context.Background(), Market{Price: 1200, Time: t0.Add(130 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	st = g.State().(map[string]any)
	if !st["paused"].(bool) || st["pauseReason"].(string) != "max_shifts" {
		t.Fatalf("expected paused by max_shifts: %+v", st)
	}
	if len(br.orders) != 0 || len(gridOrders(g)) != 0 {
		t.Fatalf("orders should be cancelled while paused: broker=%d grid=%d", len(br.orders), len(gridOrders(g)))
	}
	if !approx(l.QuoteLocked(), 0) || !approx(l.BaseLocked(), 0) {
		t.Fatalf("funds should be released while paused: q=%v b=%v", l.QuoteLocked(), l.BaseLocked())
	}
	if d := g.Describe(); !contains(d, "Paused by grid protection") || !contains(d, "2.00%") {
		t.Fatalf("paused describe = %q", d)
	}
	// Small move does not resume.
	if err := g.OnTick(context.Background(), Market{Price: 1210, Time: t0.Add(140 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	if !g.State().(map[string]any)["paused"].(bool) {
		t.Fatal("paused grid should not resume on tiny move")
	}
	// Significant price move (>2%) resumes, recenters, and resets shift count.
	if err := g.OnTick(context.Background(), Market{Price: 1230, Time: t0.Add(150 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	st = g.State().(map[string]any)
	if st["paused"].(bool) || st["shiftsUsed"].(int) != 0 || !approx(st["center"].(float64), 1230) {
		t.Fatalf("expected resume at 1230: %+v", st)
	}
	if len(gridOrders(g)) != 5 {
		t.Fatalf("expected fresh grid orders after resume, got %d", len(gridOrders(g)))
	}
	events := g.DrainEvents()
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type+":"+ev.Reason)
	}
	joined := strings.Join(kinds, ",")
	for _, want := range []string{"grid.shifted:max_loss", "grid.paused:max_shifts", "grid.resumed:price_move"} {
		if !strings.Contains(joined, want) {
			t.Errorf("events missing %s: %v", want, kinds)
		}
	}
}

func TestGridPauseResumeOnPauseDuration(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGrid(br)
	t0 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	params := gridParamsProtected(200, 4, 0.01, map[string]any{
		"maxLoss": 50.0, "maxLossPct": 0.0, "maxShifts": 1.0, "minShiftInterval": 0.0,
		"shiftThresholdMultiplier": 0.0, "priceChangeThreshold": 0.5,
		"pauseDuration": "10m",
	})
	if err := g.Init(context.Background(), Market{Price: 2000, Time: t0}, params, l); err != nil {
		t.Fatal(err)
	}
	if err := g.OnTick(context.Background(), Market{Price: 1500, Time: t0}); err != nil {
		t.Fatal(err)
	}
	if err := g.OnTick(context.Background(), Market{Price: 1200, Time: t0.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if !g.State().(map[string]any)["paused"].(bool) {
		t.Fatal("expected paused")
	}
	// Same price before pause duration passes: still paused.
	if err := g.OnTick(context.Background(), Market{Price: 1200, Time: t0.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if !g.State().(map[string]any)["paused"].(bool) {
		t.Fatal("should still be paused before duration")
	}
	// Duration elapsed -> resume even without price movement.
	if err := g.OnTick(context.Background(), Market{Price: 1200, Time: t0.Add(11 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	st := g.State().(map[string]any)
	if st["paused"].(bool) || st["shiftsUsed"].(int) != 0 {
		t.Fatalf("expected resume after duration: %+v", st)
	}
	events := g.DrainEvents()
	found := false
	for _, ev := range events {
		if ev.Type == "grid.resumed" && ev.Reason == "pause_elapsed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected resumed pause_elapsed event, got %+v", events)
	}
}

func TestParseGridProtectionParams(t *testing.T) {
	p, err := parseGridParamsWithDefaults(map[string]any{
		"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01,
		"maxLoss": 50.0, "maxShifts": 3.0, "minShiftInterval": "30s",
		"shiftThresholdMultiplier": 2.5, "priceChangeThreshold": 0.01,
		"pauseDuration": 120.0,
	}, DefaultGridProtection())
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxLoss != 50 || p.MaxShifts != 3 || p.MinShiftInterval != 30*time.Second ||
		p.ShiftThresholdMultiplier != 2.5 || p.PriceChangeThreshold != 0.01 || p.PauseDuration != 2*time.Minute {
		t.Fatalf("unexpected protection: %+v", p.GridProtection)
	}
	// Defaults applied when omitted.
	plain, err := parseGridParams(map[string]any{"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01})
	if err != nil {
		t.Fatal(err)
	}
	def := DefaultGridProtection()
	if plain.GridProtection != def {
		t.Fatalf("defaults = %+v, want %+v", plain.GridProtection, def)
	}
	// Explicit zero disables a protection field.
	zeroed, err := parseGridParams(map[string]any{"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01, "maxLoss": 0.0, "shiftThresholdMultiplier": 0.0})
	if err != nil || zeroed.MaxLoss != 0 || zeroed.ShiftThresholdMultiplier != 0 {
		t.Fatalf("explicit zero not respected: %+v err=%v", zeroed.GridProtection, err)
	}
	if _, err := parseGridParams(map[string]any{"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01, "maxLoss": -1.0}); err == nil {
		t.Error("negative maxLoss should error")
	}
	if _, err := parseGridParams(map[string]any{"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01, "pauseDuration": "bad"}); err == nil {
		t.Error("invalid duration should error")
	}
}

func TestGuardedGridDelegatesGridProtection(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 2000)
	g := NewGuardedGrid(br)
	params := map[string]any{
		"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01,
		"lookback": 2.0, "maxTrendPct": 100.0, "maxVolPct": 100.0,
		"maxLoss": 0.0, "maxLossPct": 0.0, "shiftThresholdMultiplier": 1.0,
	}
	if err := g.Init(context.Background(), Market{Price: 2000}, params, l); err != nil {
		t.Fatal(err)
	}
	// Warm up the guard window; huge thresholds keep the guard active.
	for _, price := range []float64{2100, 2300} {
		if err := g.OnTick(context.Background(), Market{Price: price}); err != nil {
			t.Fatal(err)
		}
	}
	st := g.State().(map[string]any)
	if st["guardPaused"].(bool) || st["paused"].(bool) {
		t.Fatalf("guard should not pause: %+v", st)
	}
	gridSt := st["grid"].(map[string]any)
	if !approx(gridSt["center"].(float64), 2300) {
		t.Fatalf("inner grid center = %v, want 2300 (|price-center|>range)", gridSt["center"])
	}
	if gridSt["shiftsUsed"].(int) != 1 {
		t.Fatalf("inner shiftsUsed = %v, want 1", gridSt["shiftsUsed"])
	}
	events := g.DrainEvents()
	found := false
	for _, ev := range events {
		if ev.Type == "grid.shifted" && ev.Reason == "price_move" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected delegated grid.shifted event, got %+v", events)
	}
}

func TestGridMaxLossPctUsesStartingValue(t *testing.T) {
	br := newMockBroker()
	// Initial worth at 2000 = 1000 quote + 1 * 2000 = 3000; 5% = 150.
	l := wallet.New(1000, 1, 2000)
	g := NewGrid(br)
	t0 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	params := gridParamsProtected(100, 4, 0.01, map[string]any{
		"maxLoss": 9999.0, "maxLossPct": 5.0, "maxShifts": 2.0,
		"shiftThresholdMultiplier": 0.0, "minShiftInterval": 0.0,
	})
	if err := g.Init(context.Background(), Market{Price: 2000, Time: t0}, params, l); err != nil {
		t.Fatal(err)
	}
	if err := g.OnTick(context.Background(), Market{Price: 1500, Time: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	st := g.State().(map[string]any)
	if st["shiftsUsed"].(int) != 1 {
		t.Fatalf("maxLossPct should have triggered a shift (absolute maxLoss=9999 would not): %+v", st)
	}
	if !approx(st["maxLoss"].(float64), 150) {
		t.Fatalf("effective maxLoss = %v, want 150", st["maxLoss"])
	}
}

func TestGridRecenterClearsPauseAndResetsShifts(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(1000, 1, 2000)
	g := NewGrid(br)
	t0 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	params := gridParamsProtected(100, 4, 0.01, map[string]any{
		"maxLossPct": 1.0, "maxLoss": 0.0, "maxShifts": 1.0,
		"shiftThresholdMultiplier": 0.0, "minShiftInterval": 0.0,
	})
	if err := g.Init(context.Background(), Market{Price: 2000, Time: t0}, params, l); err != nil {
		t.Fatal(err)
	}
	_ = g.OnTick(context.Background(), Market{Price: 1500, Time: t0.Add(time.Minute)})
	_ = g.OnTick(context.Background(), Market{Price: 1400, Time: t0.Add(2 * time.Minute)})
	if !g.State().(map[string]any)["paused"].(bool) {
		t.Fatal("expected grid to pause after maxShifts")
	}
	if err := g.Recenter(context.Background(), 1600); err != nil {
		t.Fatalf("Recenter failed: %v", err)
	}
	st := g.State().(map[string]any)
	if st["paused"].(bool) || st["shiftsUsed"].(int) != 0 || !approx(st["center"].(float64), 1600) {
		t.Fatalf("state after recenter = %+v", st)
	}
	if len(gridOrders(g)) != 5 {
		t.Fatalf("orders after recenter = %d, want 5", len(gridOrders(g)))
	}
	events := g.DrainEvents()
	found := false
	for _, ev := range events {
		if ev.Type == "grid.recentered" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing grid.recentered event in %+v", events)
	}
}

func TestGuardedGridRecenterClearsGuardPause(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 100)
	g := NewGuardedGrid(br)
	params := map[string]any{
		"priceRange": 20.0, "gridSize": 4.0, "tradeAmount": 0.01,
		"lookback": 3.0, "maxTrendPct": 1.0, "maxVolPct": 5.0,
		"maxLoss": 0.0, "maxLossPct": 0.0, "shiftThresholdMultiplier": 0.0,
	}
	if err := g.Init(context.Background(), Market{Price: 100}, params, l); err != nil {
		t.Fatal(err)
	}
	for _, p := range []float64{101, 102, 103, 104} {
		if err := g.OnTick(context.Background(), Market{Price: p}); err != nil {
			t.Fatal(err)
		}
	}
	if !g.State().(map[string]any)["paused"].(bool) {
		t.Fatal("expected guard pause")
	}
	if err := g.Recenter(context.Background(), 104); err != nil {
		t.Fatalf("Recenter failed: %v", err)
	}
	st := g.State().(map[string]any)
	if st["paused"].(bool) || st["guardPaused"].(bool) {
		t.Fatalf("recenter should clear guard pause: %+v", st)
	}
	if len(br.orders) == 0 {
		t.Fatal("expected fresh orders after recenter")
	}
}
