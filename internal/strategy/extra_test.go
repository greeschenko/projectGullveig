package strategy

import (
	"context"
	"testing"

	"greeschenko/projectGullveig/internal/exchange"
	"greeschenko/projectGullveig/internal/wallet"
)

func TestDCAInitBuyFillSell(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 0, 1000)
	d := NewDCA(br)
	params := map[string]any{"buyQuote": 1000.0, "dropStepPct": 2.0, "takeProfitPct": 5.0}
	if err := d.Init(context.Background(), Market{Symbol: "ETHUSDT", Price: 1000}, params, l); err != nil {
		t.Fatal(err)
	}
	if len(br.orders) != 1 {
		t.Fatalf("expected initial buy order, got %d", len(br.orders))
	}
	buy := br.orders["o1"]
	if buy.side != exchange.OrderSideBuy || buy.price != 1000 || buy.qty != 1 {
		t.Fatalf("unexpected buy order: %+v", buy)
	}
	if !approx(l.QuoteLocked(), 1000) {
		t.Fatalf("quote locked = %v", l.QuoteLocked())
	}
	if err := d.OnFill(context.Background(), Fill{OrderID: "o1", Side: exchange.OrderSideBuy, Price: 1000, Qty: 1}); err != nil {
		t.Fatal(err)
	}
	// Sell target = 1050 for full qty.
	if len(br.orders) != 2 {
		t.Fatalf("expected take-profit sell order, got %d", len(br.orders))
	}
	sell := br.orders["o2"]
	if sell.side != exchange.OrderSideSell || sell.price != 1050 || sell.qty != 1 {
		t.Fatalf("unexpected sell: %+v", sell)
	}
	if err := d.OnFill(context.Background(), Fill{OrderID: "o2", Side: exchange.OrderSideSell, Price: 1050, Qty: 1}); err != nil {
		t.Fatal(err)
	}
	if !approx(l.Realized(), 50) {
		t.Fatalf("realized = %v, want 50", l.Realized())
	}
	// Next buy waits for a 2% drop from 1050 => 1029.
	st := d.State().(map[string]any)
	if !approx(st["nextBuyPrice"].(float64), 1029) {
		t.Fatalf("nextBuyPrice = %v", st["nextBuyPrice"])
	}
	if err := d.OnTick(context.Background(), Market{Price: 1035}); err != nil {
		t.Fatal(err)
	}
	if len(br.orders) != 2 {
		t.Fatal("should not buy before drop step")
	}
	if err := d.OnTick(context.Background(), Market{Price: 1028}); err != nil {
		t.Fatal(err)
	}
	if len(br.orders) != 3 {
		t.Fatal("expected new buy after drop step")
	}
}

func TestMomentumCrossoverTrade(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 0, 100)
	m := NewMomentum(br)
	params := map[string]any{"fastTicks": 2.0, "slowTicks": 4.0, "tradeQuote": 500.0}
	mkt := Market{Symbol: "ETHUSDT", Price: 100}
	if err := m.Init(context.Background(), mkt, params, l); err != nil {
		t.Fatal(err)
	}
	// Rising prices: fast > slow -> buy order.
	for _, p := range []float64{101, 102, 103, 104} {
		if err := m.OnTick(context.Background(), Market{Price: p}); err != nil {
			t.Fatal(err)
		}
	}
	if len(br.orders) != 1 {
		t.Fatalf("expected buy order, orders=%v", br.orders)
	}
	var buy mockOrder
	var buyID string
	for id, o := range br.orders {
		buyID, buy = id, o
	}
	if buy.side != exchange.OrderSideBuy {
		t.Fatalf("expected buy, got %+v", buy)
	}
	if err := m.OnFill(context.Background(), Fill{OrderID: buyID, Side: exchange.OrderSideBuy, Price: buy.price, Qty: buy.qty}); err != nil {
		t.Fatal(err)
	}
	if l.BaseFree() <= 0 {
		t.Fatal("expected base position after buy fill")
	}
	// Falling prices: fast < slow -> sell order.
	for _, p := range []float64{100, 98, 96, 94} {
		if err := m.OnTick(context.Background(), Market{Price: p}); err != nil {
			t.Fatal(err)
		}
	}
	if len(br.orders) != 2 {
		t.Fatalf("expected sell order after downtrend, orders=%v", br.orders)
	}
	var sell mockOrder
	var sellID string
	for id, o := range br.orders {
		if id == buyID {
			continue
		}
		sellID, sell = id, o
	}
	if sell.side != exchange.OrderSideSell {
		t.Fatalf("expected sell, got %+v", sell)
	}
	if err := m.OnFill(context.Background(), Fill{OrderID: sellID, Side: exchange.OrderSideSell, Price: sell.price, Qty: sell.qty}); err != nil {
		t.Fatal(err)
	}
	if l.BaseFree()+l.BaseLocked() > 1e-12 {
		t.Fatalf("expected flat after sell fill, base=%v", l.BaseFree()+l.BaseLocked())
	}
}

func TestGuardedGridPausesOnTrendAndResumes(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 100)
	g := NewGuardedGrid(br)
	params := map[string]any{
		"priceRange": 20.0, "gridSize": 4.0, "tradeAmount": 0.01,
		"lookback": 3.0, "maxTrendPct": 1.0, "maxVolPct": 5.0,
	}
	if err := g.Init(context.Background(), Market{Price: 100}, params, l); err != nil {
		t.Fatal(err)
	}
	initialOrders := len(br.orders)
	if initialOrders == 0 {
		t.Fatal("expected initial grid orders")
	}
	// Strong uptrend over lookback (4 ticks + 3%) should cancel orders and pause.
	for _, p := range []float64{101, 102, 103, 104} {
		if err := g.OnTick(context.Background(), Market{Price: p}); err != nil {
			t.Fatal(err)
		}
	}
	st := g.State().(map[string]any)
	if !st["paused"].(bool) {
		t.Fatalf("expected paused after trend: %+v", st)
	}
	if len(br.orders) != 0 {
		t.Fatalf("expected all grid orders cancelled while paused, got %d", len(br.orders))
	}
	// Stable prices for lookback window should resume and place orders again.
	for i := 0; i < 4; i++ {
		if err := g.OnTick(context.Background(), Market{Price: 104}); err != nil {
			t.Fatal(err)
		}
	}
	st = g.State().(map[string]any)
	if st["paused"].(bool) {
		t.Fatalf("expected resumed after stabilization: %+v", st)
	}
	if len(br.orders) == 0 {
		t.Fatal("expected grid orders after resume")
	}
}

func TestStrategyDescribeAndOpenOrders(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 2, 2000)
	// own each strategy with init to test descriptions/open orders extraction
	dg := NewGrid(br)
	_ = dg.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l)
	if d := dg.Describe(); d == "" || !contains(d, "open orders") {
		t.Fatalf("grid describe = %q", d)
	}
	if len(OpenOrders(dg.State())) == 0 {
		t.Fatal("expected grid open orders")
	}
	gg := NewGuardedGrid(br)
	if err := gg.Init(context.Background(), Market{Price: 2000}, map[string]any{"priceRange": 200.0, "gridSize": 4.0, "tradeAmount": 0.01, "lookback": 3.0, "maxTrendPct": 1.0, "maxVolPct": 5.0}, l); err != nil {
		t.Fatal(err)
	}
	if d := gg.Describe(); d == "" || !contains(d, "guard") {
		t.Fatalf("guarded describe = %q", d)
	}
	dca := NewDCA(br)
	if err := dca.Init(context.Background(), Market{Price: 2000}, map[string]any{"buyQuote": 100.0}, l); err != nil {
		t.Fatal(err)
	}
	if d := dca.Describe(); !contains(d, "buy") {
		t.Fatalf("dca describe = %q", d)
	}
	mom := NewMomentum(br)
	if err := mom.Init(context.Background(), Market{Price: 2000}, map[string]any{"fastTicks": 2.0, "slowTicks": 4.0, "tradeQuote": 100.0}, l); err != nil {
		t.Fatal(err)
	}
	if d := mom.Describe(); !contains(d, "SMA") && !contains(d, "Holding") {
		t.Fatalf("momentum describe = %q", d)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestStrategyReconfigureAndTelemetry(t *testing.T) {
	br := newMockBroker()
	l := wallet.New(10000, 1, 100)
	m := NewMomentum(br)
	params := map[string]any{"fastTicks": 2.0, "slowTicks": 3.0, "tradeQuote": 100.0}
	if err := m.Init(context.Background(), Market{Price: 100}, params, l); err != nil {
		t.Fatal(err)
	}
	for _, p := range []float64{101, 102} {
		_ = m.OnTick(context.Background(), Market{Price: p})
	}
	tel := m.Telemetry()
	if tel["pricesCount"].(int) < 2 || tel["params"] == nil {
		t.Fatalf("momentum telemetry = %+v", tel)
	}
	if err := m.Reconfigure(context.Background(), map[string]any{"fastTicks": 2.0, "slowTicks": 4.0, "tradeQuote": 200.0}); err != nil {
		t.Fatalf("reconfigure: %v", err)
	}
	if m.Telemetry()["params"].(map[string]any)["tradeQuote"].(float64) != 200 {
		t.Fatal("momentum params not updated")
	}
	d := NewDCA(br)
	l2 := wallet.New(1000, 0, 100)
	if err := d.Init(context.Background(), Market{Price: 100}, map[string]any{"buyQuote": 100.0}, l2); err != nil {
		t.Fatal(err)
	}
	if d.Telemetry()["nextBuyPrice"] == nil {
		t.Fatal("dca telemetry missing")
	}
	if err := d.Reconfigure(context.Background(), map[string]any{"takeProfitPct": 3.0}); err != nil {
		t.Fatal(err)
	}
	if d.Telemetry()["params"].(map[string]any)["takeProfitPct"].(float64) != 3 {
		t.Fatal("dca params not updated")
	}
	// Grid hot geometry/protection update preserves ledger and re-places orders.
	g := NewGrid(br)
	l3 := wallet.New(10000, 1, 2000)
	if err := g.Init(context.Background(), Market{Price: 2000}, gridParams(200, 4, 0.01), l3); err != nil {
		t.Fatal(err)
	}
	_ = g.OnTick(context.Background(), Market{Price: 2010})
	if err := g.Reconfigure(context.Background(), map[string]any{"gridSize": 6.0, "maxShifts": 4.0}); err != nil {
		t.Fatalf("grid reconfigure: %v", err)
	}
	if len(gridOrders(g)) != 7 {
		t.Fatalf("grid re-placed orders = %d, want 7", len(gridOrders(g)))
	}
	if g.Telemetry()["maxShifts"].(int) != 4 {
		t.Fatalf("grid telemetry not updated: %+v", g.Telemetry())
	}
}
