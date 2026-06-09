package exchange

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/adshao/go-binance/v2"
	"greeschenko/projectGullveig/internal/config"
)

type BinanceStreamer struct {
	client       *binance.Client
	cfg          *config.Config
	closeCh      chan struct{}
	wg           sync.WaitGroup
	mu           sync.Mutex
	listenKey    string
	tickerDone   chan struct{}
	userDataDone chan struct{}
}

func NewBinanceStreamer(cfg *config.Config) (*BinanceStreamer, error) {
	var apiKey, secretKey string

	switch cfg.Mode {
	case "live":
		apiKey = cfg.API.Live.Key
		secretKey = cfg.API.Live.Secret
	case "testnet":
		apiKey = cfg.API.Testnet.Key
		secretKey = cfg.API.Testnet.Secret
		binance.UseTestnet = true
	default:
		return nil, fmt.Errorf("unsupported mode: %s", cfg.Mode)
	}

	bs := &BinanceStreamer{
		client:  binance.NewClient(apiKey, secretKey),
		cfg:     cfg,
		closeCh: make(chan struct{}),
	}

	if cfg.Mode == "testnet" && cfg.API.Testnet.Endpoint != "" {
		bs.client.BaseURL = cfg.API.Testnet.Endpoint
	}

	return bs, nil
}

func (bs *BinanceStreamer) StreamTicker(ctx context.Context, symbol string) (<-chan Ticker, <-chan error, error) {
	tickerCh := make(chan Ticker)
	errCh := make(chan error, 10)

	handler := func(event *binance.WsMarketStatEvent) {
		price, err := strconv.ParseFloat(event.LastPrice, 64)
		if err != nil {
			select {
			case errCh <- fmt.Errorf("parse ticker price: %w", err):
			default:
			}
			return
		}
		select {
		case tickerCh <- Ticker{
			Symbol: event.Symbol,
			Price:  price,
			Time:   time.Now(),
		}:
		case <-bs.closeCh:
		}
	}

	errHandler := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	done, _, err := binance.WsMarketStatServe(symbol, handler, errHandler)
	if err != nil {
		return nil, nil, fmt.Errorf("start ticker stream: %w", err)
	}

	bs.mu.Lock()
	bs.tickerDone = done
	bs.mu.Unlock()

	bs.wg.Add(1)
	go func() {
		defer bs.wg.Done()
		select {
		case <-done:
			close(tickerCh)
		case <-bs.closeCh:
		}
	}()

	return tickerCh, errCh, nil
}

func (bs *BinanceStreamer) StreamUserData(ctx context.Context) (<-chan OrderUpdate, <-chan error, error) {
	orderCh := make(chan OrderUpdate)
	errCh := make(chan error, 10)

	listenKey, err := bs.client.NewStartUserStreamService().Do(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("create listen key: %w", err)
	}

	bs.mu.Lock()
	bs.listenKey = listenKey
	bs.mu.Unlock()

	handler := func(event *binance.WsUserDataEvent) {
		if event.Event != binance.UserDataEventTypeExecutionReport {
			return
		}

		price, _ := strconv.ParseFloat(event.OrderUpdate.Price, 64)
		qty, _ := strconv.ParseFloat(event.OrderUpdate.Volume, 64)
		filledQty, _ := strconv.ParseFloat(event.OrderUpdate.FilledVolume, 64)

		update := OrderUpdate{
			OrderID:        fmt.Sprintf("%d", event.OrderUpdate.Id),
			Symbol:         event.OrderUpdate.Symbol,
			Side:           OrderSide(event.OrderUpdate.Side),
			Type:           OrderType(event.OrderUpdate.Type),
			Status:         OrderStatus(event.OrderUpdate.Status),
			Price:          price,
			Quantity:       qty,
			FilledQuantity: filledQty,
			IsTrade:        event.OrderUpdate.ExecutionType == "TRADE",
			TradeID:        event.OrderUpdate.TradeId,
		}

		select {
		case orderCh <- update:
		case <-bs.closeCh:
		}
	}

	errHandler := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	done, _, err := binance.WsUserDataServe(listenKey, handler, errHandler)
	if err != nil {
		return nil, nil, fmt.Errorf("start user data stream: %w", err)
	}

	bs.mu.Lock()
	bs.userDataDone = done
	bs.mu.Unlock()

	bs.wg.Add(1)
	go func() {
		defer bs.wg.Done()
		select {
		case <-done:
			close(orderCh)
		case <-bs.closeCh:
		}
	}()

	go bs.keepaliveListenKey(ctx, listenKey)

	return orderCh, errCh, nil
}

func (bs *BinanceStreamer) keepaliveListenKey(ctx context.Context, listenKey string) {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			err := bs.client.NewKeepaliveUserStreamService().ListenKey(listenKey).Do(ctx)
			if err != nil {
				return
			}
		case <-bs.closeCh:
			return
		}
	}
}

func (bs *BinanceStreamer) Close() error {
	close(bs.closeCh)

	bs.mu.Lock()
	listenKey := bs.listenKey
	bs.mu.Unlock()

	if listenKey != "" {
		_ = bs.client.NewCloseUserStreamService().ListenKey(listenKey).Do(context.Background())
	}

	bs.wg.Wait()
	return nil
}
