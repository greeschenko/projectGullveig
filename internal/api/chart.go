package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/strategy"
)

type chartKline struct {
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume float64   `json:"volume"`
}

type chartTrade struct {
	Time  time.Time `json:"time"`
	BotID string    `json:"botId"`
	Side  string    `json:"side"`
	Price float64   `json:"price"`
	Qty   float64   `json:"qty"`
}

type chartOrder struct {
	BotID string  `json:"botId"`
	ID    string  `json:"id"`
	Side  string  `json:"side"`
	Price float64 `json:"price"`
	Qty   float64 `json:"qty"`
}

type chartData struct {
	Symbol   string       `json:"symbol"`
	Interval string       `json:"interval"`
	Klines   []chartKline `json:"klines"`
	Trades   []chartTrade `json:"trades"`
	Orders   []chartOrder `json:"orders"`
}

// handleChartData returns candles, trade markers and open order price levels
// for one symbol, normalized for the overview chart.
func (s *Server) handleChartData(w http.ResponseWriter, r *http.Request) {
	symbol := r.URL.Query().Get("symbol")
	if symbol == "" {
		writeError(w, http.StatusBadRequest, "symbol is required")
		return
	}
	interval := queryDefault(r, "interval", "5m")
	limit := queryInt(r, "limit", 200)
	if limit < 20 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}
	ks, err := s.fetchKlines(r.Context(), symbol, interval, limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	out := chartData{Symbol: symbol, Interval: interval, Klines: make([]chartKline, 0, len(ks)), Trades: []chartTrade{}, Orders: []chartOrder{}}
	for _, k := range ks {
		out.Klines = append(out.Klines, chartKline{
			Time: k.OpenTime, Open: k.Open, High: k.High, Low: k.Low, Close: k.Close, Volume: k.Volume,
		})
	}
	if s.trades != nil {
		if raw, err := s.trades("", 1000); err == nil {
			if b, err := json.Marshal(raw); err == nil {
				var rows []struct {
					BotID  string    `json:"BotID"`
					Symbol string    `json:"Symbol"`
					Side   string    `json:"Side"`
					Price  float64   `json:"Price"`
					Qty    float64   `json:"Qty"`
					TS     time.Time `json:"TS"`
				}
				if json.Unmarshal(b, &rows) == nil {
					for _, t := range rows {
						if !strings.EqualFold(t.Symbol, symbol) {
							continue
						}
						out.Trades = append(out.Trades, chartTrade{
							Time: t.TS, BotID: t.BotID, Side: strings.ToUpper(t.Side), Price: t.Price, Qty: t.Qty,
						})
					}
				}
			}
		}
	}
	for _, rec := range s.mgr.List() {
		if !strings.EqualFold(rec.Symbol, symbol) {
			continue
		}
		for _, o := range strategy.OpenOrders(rec.Bot.State()) {
			out.Orders = append(out.Orders, chartOrder{
				BotID: rec.ID, ID: o.ID, Side: string(o.Side), Price: o.Price, Qty: o.Qty,
			})
		}
	}
	if len(out.Trades) > 300 {
		out.Trades = out.Trades[len(out.Trades)-300:]
	}
	writeJSON(w, http.StatusOK, out)
}
