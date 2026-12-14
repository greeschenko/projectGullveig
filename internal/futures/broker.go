package futures

import (
	"context"
	"strconv"
	"time"

	fbinance "github.com/adshao/go-binance/v2/futures"

	"greeschenko/projectGullveig/internal/exchange"
)

// Broker is the minimal futures execution interface needed by the pairs runner.
type Broker interface {
	Klines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error)
	PlaceMarket(ctx context.Context, symbol string, side exchange.OrderSide, qty float64, reduceOnly bool) (string, error)
	Position(ctx context.Context, symbol string) (float64, error)
}

// BinanceBroker implements Broker on Binance USDT-M futures (testnet/live).
type BinanceBroker struct {
	c *fbinance.Client
}

func NewBinance(apiKey, secret, endpoint string) *BinanceBroker {
	c := fbinance.NewClient(apiKey, secret)
	if endpoint != "" {
		c.BaseURL = endpoint
	}
	return &BinanceBroker{c: c}
}

func pf(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func (b *BinanceBroker) Klines(ctx context.Context, symbol, interval string, limit int) ([]exchange.Kline, error) {
	res, err := b.c.NewKlinesService().Symbol(symbol).Interval(interval).Limit(limit).Do(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]exchange.Kline, 0, len(res))
	for _, k := range res {
		out = append(out, exchange.Kline{
			OpenTime: time.UnixMilli(k.OpenTime),
			Open:     pf(k.Open), High: pf(k.High), Low: pf(k.Low), Close: pf(k.Close), Volume: pf(k.Volume),
		})
	}
	return out, nil
}

func (b *BinanceBroker) PlaceMarket(ctx context.Context, symbol string, side exchange.OrderSide, qty float64, reduceOnly bool) (string, error) {
	fs := fbinance.SideTypeBuy
	if side == exchange.OrderSideSell {
		fs = fbinance.SideTypeSell
	}
	resp, err := b.c.NewCreateOrderService().
		Symbol(symbol).
		Side(fs).
		Type(fbinance.OrderTypeMarket).
		Quantity(strconv.FormatFloat(qty, 'f', -1, 64)).
		ReduceOnly(reduceOnly).
		Do(ctx)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(resp.OrderID, 10), nil
}

func (b *BinanceBroker) Position(ctx context.Context, symbol string) (float64, error) {
	res, err := b.c.NewGetPositionRiskService().Symbol(symbol).Do(ctx)
	if err != nil {
		return 0, err
	}
	for _, p := range res {
		if p.Symbol == symbol {
			return pf(p.PositionAmt), nil
		}
	}
	return 0, nil
}
