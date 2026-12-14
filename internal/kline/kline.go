package kline

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

// Fetch downloads up to total candles via paginated public klines (no API key).
func Fetch(endpoint, symbol, interval string, total int) ([]exchange.Kline, error) {
	var all []exchange.Kline
	endTime := time.Now().UnixMilli()
	for len(all) < total {
		url := fmt.Sprintf("%s/api/v3/klines?symbol=%s&interval=%s&limit=1000&endTime=%d", endpoint, symbol, interval, endTime)
		resp, err := http.Get(url)
		if err != nil {
			return nil, err
		}
		var raw [][]json.RawMessage
		err = json.NewDecoder(resp.Body).Decode(&raw)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			break
		}
		chunk := make([]exchange.Kline, 0, len(raw))
		for _, k := range raw {
			if len(k) < 6 {
				continue
			}
			ot, _ := strconv.ParseInt(strings.Trim(string(k[0]), `"`), 10, 64)
			open, _ := strconv.ParseFloat(strings.Trim(string(k[1]), `"`), 64)
			high, _ := strconv.ParseFloat(strings.Trim(string(k[2]), `"`), 64)
			low, _ := strconv.ParseFloat(strings.Trim(string(k[3]), `"`), 64)
			cl, _ := strconv.ParseFloat(strings.Trim(string(k[4]), `"`), 64)
			vol, _ := strconv.ParseFloat(strings.Trim(string(k[5]), `"`), 64)
			chunk = append(chunk, exchange.Kline{
				OpenTime: time.UnixMilli(ot), Open: open, High: high, Low: low, Close: cl, Volume: vol,
			})
		}
		all = append(chunk, all...)
		firstOT, _ := strconv.ParseInt(strings.Trim(string(raw[0][0]), `"`), 10, 64)
		endTime = time.UnixMilli(firstOT).Add(-time.Millisecond).UnixMilli()
		if len(chunk) < 1000 {
			break
		}
	}
	if len(all) > total {
		all = all[len(all)-total:]
	}
	return all, nil
}

// Align returns closing prices of two symbols aligned by OpenTime.
func Align(a, b []exchange.Kline) (pa, pb []float64) {
	mb := make(map[int64]float64, len(b))
	for _, k := range b {
		mb[k.OpenTime.UnixMilli()] = k.Close
	}
	type pr struct {
		ts   int64
		a, b float64
	}
	var ps []pr
	for _, k := range a {
		ts := k.OpenTime.UnixMilli()
		if v, ok := mb[ts]; ok {
			ps = append(ps, pr{ts, k.Close, v})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].ts < ps[j].ts })
	pa = make([]float64, len(ps))
	pb = make([]float64, len(ps))
	for i, x := range ps {
		pa[i] = x.a
		pb[i] = x.b
	}
	return pa, pb
}
