package forecast

import (
	"math"
	"time"

	"greeschenko/projectGullveig/internal/backtest"
	"greeschenko/projectGullveig/internal/exchange"
)

// ForwardConfig controls forward (out-of-sample, live) forecast evaluation.
type ForwardConfig struct {
	GridSize    int
	FeeRate     float64
	BudgetQuote float64
	BudgetBase  float64
	MaxAmount   float64
	Horizon     int // bars after prediction used to evaluate outcomes
}

func (c ForwardConfig) withDefaults() ForwardConfig {
	if c.GridSize <= 0 {
		c.GridSize = 20
	}
	if c.FeeRate <= 0 {
		c.FeeRate = 0.001
	}
	if c.BudgetQuote <= 0 {
		c.BudgetQuote = 300
	}
	if c.BudgetBase <= 0 {
		c.BudgetBase = 0.15
	}
	if c.MaxAmount <= 0 {
		c.MaxAmount = 0.01
	}
	if c.Horizon <= 0 {
		c.Horizon = 4
	}
	return c
}

// Prediction is a causal forecast snapshot recorded at bar close and evaluated
// against future bars strictly after BarTime.
type Prediction struct {
	Time                time.Time `json:"time"`
	BarTime             time.Time `json:"barTime"`
	Symbol              string    `json:"symbol"`
	Interval            string    `json:"interval"`
	Horizon             int       `json:"horizonBars"`
	Price               float64   `json:"price"`
	Regime              string    `json:"regime"`
	GridViable          bool      `json:"gridViable"`
	Direction           string    `json:"direction"`
	DirectionScore      float64   `json:"directionScore"`
	DirectionConfidence float64   `json:"directionConfidence"`
	VolForecastPct      float64   `json:"volForecastPct"`
	AbsVolForecastPct   float64   `json:"absVolForecastPct"`
	RangeForecastPct    float64   `json:"rangeForecastPct"`
	TrendZ              float64   `json:"trendZ"`
	ATR                 float64   `json:"atr"`
	SuggestedStep       float64   `json:"suggestedStep"`
	SuggestedPriceRange float64   `json:"suggestedPriceRange"`
	Reason              string    `json:"reason,omitempty"`
}

// PredictionFromForecast builds a forward prediction from a Forecast.
func PredictionFromForecast(now time.Time, symbol, interval string, horizon int, f Forecast) Prediction {
	if horizon <= 0 {
		horizon = 4
	}
	return Prediction{
		Time: now.UTC(), BarTime: f.AsOf.UTC(), Symbol: symbol, Interval: interval,
		Horizon: horizon, Price: f.LastPrice, Regime: f.Regime, GridViable: f.GridViable,
		Direction: f.Direction, DirectionScore: f.DirectionScore,
		DirectionConfidence: f.Confidence, VolForecastPct: f.VolForecastPct,
		AbsVolForecastPct: f.AbsVolForecastPct, RangeForecastPct: f.RangeForecastPct,
		TrendZ: f.TrendZ, ATR: f.ATR,
		SuggestedStep: f.SuggestedStep, SuggestedPriceRange: f.SuggestedPriceRange,
		Reason: f.Reason,
	}
}

// Outcome is a Prediction evaluated on realized future bars.
type Outcome struct {
	Prediction
	EvalBarTime         time.Time `json:"evalBarTime"`
	ExitPrice           float64   `json:"exitPrice"`
	ReturnPct           float64   `json:"returnPct"`
	DirectionApplicable bool      `json:"directionApplicable"`
	DirectionHit        bool      `json:"directionHit"`
	VolRealizedPct      float64   `json:"volRealizedPct"`
	NextAbsReturnPct    float64   `json:"nextAbsReturnPct"`
	NextRangePct        float64   `json:"nextRangePct"`
	GridProfit          float64   `json:"gridProfit"`
	GridHoldProfit      float64   `json:"gridHoldProfit"`
	GridAlpha           float64   `json:"gridAlpha"`
	GridFills           int       `json:"gridFills"`
}

// EvaluatePrediction evaluates pred using future closed bars strictly after
// pred.BarTime. It returns false if fewer than pred.Horizon future bars exist.
func EvaluatePrediction(pred Prediction, future []exchange.Kline, cfg ForwardConfig) (Outcome, bool) {
	cfg = cfg.withDefaults()
	if pred.Horizon <= 0 {
		pred.Horizon = cfg.Horizon
	}
	h := pred.Horizon
	if pred.Price <= 0 || len(future) < h {
		return Outcome{}, false
	}
	// Only bars strictly after the prediction bar are valid future bars.
	start := 0
	for start < len(future) && !future[start].OpenTime.After(pred.BarTime) {
		start++
	}
	if len(future)-start < h {
		return Outcome{}, false
	}
	window := future[start : start+h]
	exit := window[h-1].Close
	if exit <= 0 {
		return Outcome{}, false
	}
	ret := exit/pred.Price - 1

	next := window[0]
	nextAbs := math.Abs(next.Close/pred.Price-1) * 100
	nextRange := nextAbs
	if next.High > next.Low && next.Low > 0 {
		nextRange = (next.High - next.Low) / pred.Price * 100
	}
	out := Outcome{
		Prediction:  pred,
		EvalBarTime: window[h-1].OpenTime, ExitPrice: exit, ReturnPct: ret * 100,
		VolRealizedPct:   realizedVolPct(pred.Price, window),
		NextAbsReturnPct: nextAbs, NextRangePct: nextRange,
	}
	switch pred.Direction {
	case DirectionUp:
		out.DirectionApplicable = true
		out.DirectionHit = ret > 0
	case DirectionDown:
		out.DirectionApplicable = true
		out.DirectionHit = ret < 0
	}

	// Simulate a grid initialized at the prediction price over the future bars.
	amt := forwardAmount(pred.Price, cfg)
	if pred.SuggestedPriceRange > 0 && amt > 0 {
		candles := make([]exchange.Kline, 0, len(window)+1)
		candles = append(candles, exchange.Kline{
			OpenTime: pred.BarTime, Open: pred.Price, High: pred.Price, Low: pred.Price, Close: pred.Price,
		})
		candles = append(candles, window...)
		res, err := backtest.RunGrid(candles, backtest.SimConfig{
			GridSize: cfg.GridSize, TradeAmount: amt, FeeRate: cfg.FeeRate,
			BudgetQuote: cfg.BudgetQuote, BudgetBase: cfg.BudgetBase,
			PriceRange: pred.SuggestedPriceRange,
		})
		if err == nil {
			out.GridProfit = res.Profit
			out.GridHoldProfit = cfg.BudgetBase * (exit - pred.Price)
			out.GridAlpha = res.Profit - out.GridHoldProfit
			out.GridFills = res.Fills
		}
	}
	return out, true
}

func realizedVolPct(entry float64, window []exchange.Kline) float64 {
	if len(window) == 0 || entry <= 0 {
		return 0
	}
	if len(window) == 1 {
		return math.Abs((window[0].Close/entry - 1) * 100)
	}
	prev := entry
	rets := make([]float64, 0, len(window))
	for _, k := range window {
		if prev > 0 {
			rets = append(rets, (k.Close-prev)/prev)
		}
		prev = k.Close
	}
	if len(rets) < 2 {
		return 0
	}
	var sum float64
	for _, r := range rets {
		sum += r
	}
	mean := sum / float64(len(rets))
	var variance float64
	for _, r := range rets {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(rets))
	return math.Sqrt(variance) * 100
}

func forwardAmount(price float64, cfg ForwardConfig) float64 {
	if price <= 0 {
		return 0
	}
	amt := (cfg.BudgetQuote * 0.5) / (price * float64(cfg.GridSize))
	amt = math.Floor(amt*1e6) / 1e6
	if amt <= 0 {
		return 0
	}
	if amt > cfg.MaxAmount {
		amt = cfg.MaxAmount
	}
	return amt
}

// ForwardStats aggregates evaluated predictions for one bucket.
type ForwardStats struct {
	N                  int     `json:"n"`
	AvgReturnPct       float64 `json:"avgReturnPct"`
	DirectionN         int     `json:"directionN"`
	DirectionHits      int     `json:"directionHits"`
	DirectionHitRate   float64 `json:"directionHitRate"`
	UpN                int     `json:"upN"`
	UpHits             int     `json:"upHits"`
	DownN              int     `json:"downN"`
	DownHits           int     `json:"downHits"`
	FlatN              int     `json:"flatN"`
	VolPredMeanPct     float64 `json:"volPredMeanPct"`
	VolRealizedMeanPct float64 `json:"volRealizedMeanPct"`
	VolMaePct          float64 `json:"volMaePct"`
	AbsVolPredMeanPct  float64 `json:"absVolPredMeanPct"`
	AbsVolRealMeanPct  float64 `json:"absVolRealMeanPct"`
	AbsVolMaePct       float64 `json:"absVolMaePct"`
	AbsVolCorr         float64 `json:"absVolCorr"`
	RangePredMeanPct   float64 `json:"rangePredMeanPct"`
	RangeRealMeanPct   float64 `json:"rangeRealMeanPct"`
	RangeMaePct        float64 `json:"rangeMaePct"`
	RangeCorr          float64 `json:"rangeCorr"`
	GridN              int     `json:"gridN"`
	GridWins           int     `json:"gridWins"`
	GridWinRate        float64 `json:"gridWinRate"`
	AvgGridProfit      float64 `json:"avgGridProfit"`
	AvgGridHold        float64 `json:"avgGridHold"`
	AvgGridAlpha       float64 `json:"avgGridAlpha"`
}

// ForwardSummary groups outcomes overall, by regime, symbol and viability.
type ForwardSummary struct {
	Overall  ForwardStats            `json:"overall"`
	ByRegime map[string]ForwardStats `json:"byRegime"`
	BySymbol map[string]ForwardStats `json:"bySymbol"`
	ByViable map[string]ForwardStats `json:"byViable"`
}

type statAcc struct {
	n                          int
	sumRet                     float64
	dirN, dirHits, upN, upHits int
	downN, downHits, flatN     int
	sumVolPred, sumVolReal     float64
	sumVolAbsErr               float64
	absP, absR, rngP, rngR     []float64
	gridN, gridWins            int
	sumGridProfit, sumGridHold float64
	sumGridAlpha               float64
}

func (a *statAcc) add(o Outcome) {
	a.n++
	a.sumRet += o.ReturnPct
	switch o.Direction {
	case DirectionUp:
		a.upN++
		if o.DirectionApplicable {
			a.dirN++
			if o.DirectionHit {
				a.dirHits++
				a.upHits++
			}
		}
	case DirectionDown:
		a.downN++
		if o.DirectionApplicable {
			a.dirN++
			if o.DirectionHit {
				a.dirHits++
				a.downHits++
			}
		}
	default:
		a.flatN++
	}
	a.sumVolPred += o.VolForecastPct
	a.sumVolReal += o.VolRealizedPct
	a.sumVolAbsErr += math.Abs(o.VolForecastPct - o.VolRealizedPct)
	a.absP = append(a.absP, o.AbsVolForecastPct)
	a.absR = append(a.absR, o.NextAbsReturnPct)
	a.rngP = append(a.rngP, o.RangeForecastPct)
	a.rngR = append(a.rngR, o.NextRangePct)
	a.gridN++
	a.sumGridProfit += o.GridProfit
	a.sumGridHold += o.GridHoldProfit
	a.sumGridAlpha += o.GridAlpha
	if o.GridProfit > 0 {
		a.gridWins++
	}
}

func (a statAcc) stats() ForwardStats {
	s := ForwardStats{
		N: a.n, DirectionN: a.dirN, DirectionHits: a.dirHits,
		UpN: a.upN, UpHits: a.upHits, DownN: a.downN, DownHits: a.downHits, FlatN: a.flatN,
		GridN: a.gridN, GridWins: a.gridWins,
	}
	if a.n > 0 {
		s.AvgReturnPct = a.sumRet / float64(a.n)
		s.VolPredMeanPct = a.sumVolPred / float64(a.n)
		s.VolRealizedMeanPct = a.sumVolReal / float64(a.n)
		s.VolMaePct = a.sumVolAbsErr / float64(a.n)
		s.AbsVolPredMeanPct = mean(a.absP)
		s.AbsVolRealMeanPct = mean(a.absR)
		s.AbsVolMaePct = mae(a.absP, a.absR)
		s.AbsVolCorr = pearson(a.absP, a.absR)
		s.RangePredMeanPct = mean(a.rngP)
		s.RangeRealMeanPct = mean(a.rngR)
		s.RangeMaePct = mae(a.rngP, a.rngR)
		s.RangeCorr = pearson(a.rngP, a.rngR)
	}
	if a.dirN > 0 {
		s.DirectionHitRate = float64(a.dirHits) / float64(a.dirN) * 100
	}
	if a.gridN > 0 {
		s.GridWinRate = float64(a.gridWins) / float64(a.gridN) * 100
		s.AvgGridProfit = a.sumGridProfit / float64(a.gridN)
		s.AvgGridHold = a.sumGridHold / float64(a.gridN)
		s.AvgGridAlpha = a.sumGridAlpha / float64(a.gridN)
	}
	return s
}

// SummarizeForward aggregates a slice of evaluated predictions.
func SummarizeForward(outcomes []Outcome) ForwardSummary {
	sum := ForwardSummary{
		ByRegime: map[string]ForwardStats{},
		BySymbol: map[string]ForwardStats{},
		ByViable: map[string]ForwardStats{},
	}
	var all statAcc
	byRegime := map[string]*statAcc{}
	bySymbol := map[string]*statAcc{}
	byViable := map[string]*statAcc{}
	for _, o := range outcomes {
		all.add(o)
		if byRegime[o.Regime] == nil {
			byRegime[o.Regime] = &statAcc{}
		}
		byRegime[o.Regime].add(o)
		if bySymbol[o.Symbol] == nil {
			bySymbol[o.Symbol] = &statAcc{}
		}
		bySymbol[o.Symbol].add(o)
		vk := "not_viable"
		if o.GridViable {
			vk = "viable"
		}
		if byViable[vk] == nil {
			byViable[vk] = &statAcc{}
		}
		byViable[vk].add(o)
	}
	sum.Overall = all.stats()
	for k, v := range byRegime {
		sum.ByRegime[k] = v.stats()
	}
	for k, v := range bySymbol {
		sum.BySymbol[k] = v.stats()
	}
	for k, v := range byViable {
		sum.ByViable[k] = v.stats()
	}
	return sum
}
