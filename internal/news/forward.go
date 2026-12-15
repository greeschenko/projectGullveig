package news

import (
	"time"

	"greeschenko/projectGullveig/internal/exchange"
)

// SnapshotPrediction is a point-in-time news sentiment snapshot recorded at
// bar close and evaluated against future bars.
type SnapshotPrediction struct {
	Time        time.Time `json:"time"`
	BarTime     time.Time `json:"barTime"`
	Symbol      string    `json:"symbol"`
	Interval    string    `json:"interval"`
	Horizon     int       `json:"horizonBars"`
	Price       float64   `json:"price"`
	Score       float64   `json:"score"`
	MarketScore float64   `json:"marketScore"`
	Label       string    `json:"label"`
	Relevant    int       `json:"relevant"`
	Articles    int       `json:"articles"`
	Threshold   float64   `json:"threshold"`
}

// SnapshotOutcome is a SnapshotPrediction evaluated on future bars.
type SnapshotOutcome struct {
	SnapshotPrediction
	EvalBarTime          time.Time `json:"evalBarTime"`
	ExitPrice            float64   `json:"exitPrice"`
	ReturnPct            float64   `json:"returnPct"`
	Applicable           bool      `json:"applicable"`
	Hit                  bool      `json:"hit"`
	DirectionalReturnPct float64   `json:"directionalReturnPct"`
}

// EvaluateSnapshot evaluates a news snapshot on future closed bars strictly
// after pred.BarTime. Bullish (score >= threshold) expects positive return;
// bearish (score <= -threshold) expects negative return. Neutral snapshots are
// not direction-applicable.
func EvaluateSnapshot(pred SnapshotPrediction, future []exchange.Kline) (SnapshotOutcome, bool) {
	if pred.Threshold <= 0 {
		pred.Threshold = 0.15
	}
	h := pred.Horizon
	if h <= 0 || pred.Price <= 0 || len(future) < h {
		return SnapshotOutcome{}, false
	}
	start := 0
	for start < len(future) && !future[start].OpenTime.After(pred.BarTime) {
		start++
	}
	if len(future)-start < h {
		return SnapshotOutcome{}, false
	}
	exit := future[start+h-1].Close
	if exit <= 0 {
		return SnapshotOutcome{}, false
	}
	ret := exit/pred.Price - 1
	out := SnapshotOutcome{
		SnapshotPrediction: pred,
		EvalBarTime:        future[start+h-1].OpenTime,
		ExitPrice:          exit,
		ReturnPct:          ret * 100,
	}
	switch {
	case pred.Score >= pred.Threshold:
		out.Applicable = true
		out.DirectionalReturnPct = ret * 100
		out.Hit = ret > 0
	case pred.Score <= -pred.Threshold:
		out.Applicable = true
		out.DirectionalReturnPct = -ret * 100
		out.Hit = ret < 0
	}
	return out, true
}

// SnapshotStats aggregates news snapshot outcomes.
type SnapshotStats struct {
	N                    int     `json:"n"`
	Applicable           int     `json:"applicable"`
	Hits                 int     `json:"hits"`
	HitRate              float64 `json:"hitRate"`
	AvgReturnPct         float64 `json:"avgReturnPct"`
	AvgDirectionalNetPct float64 `json:"avgDirectionalNetPct"`
	BullishN             int     `json:"bullishN"`
	BullishHits          int     `json:"bullishHits"`
	BullishAvgNetPct     float64 `json:"bullishAvgNetPct"`
	BearishN             int     `json:"bearishN"`
	BearishHits          int     `json:"bearishHits"`
	BearishAvgNetPct     float64 `json:"bearishAvgNetPct"`
	NeutralN             int     `json:"neutralN"`
	NeutralAvgReturnPct  float64 `json:"neutralAvgReturnPct"`
}

// SnapshotSummary groups news snapshot performance overall and by symbol.
type SnapshotSummary struct {
	Overall  SnapshotStats            `json:"overall"`
	BySymbol map[string]SnapshotStats `json:"bySymbol"`
	FeeRate  float64                  `json:"feeRate"`
}

// SummarizeSnapshots aggregates snapshot outcomes. Net directional returns
// subtract 2*fee for applicable (bullish/bearish) signals.
func SummarizeSnapshots(outcomes []SnapshotOutcome, fee float64) SnapshotSummary {
	sum := SnapshotSummary{BySymbol: map[string]SnapshotStats{}, FeeRate: fee}
	type acc struct {
		n, applicable, hits              int
		sumRet, sumDirNet                float64
		bullN, bullHits, bearN, bearHits int
		bullSumNet, bearSumNet           float64
		neutN                            int
		neutSumRet                       float64
	}
	add := func(a *acc, o SnapshotOutcome) {
		a.n++
		a.sumRet += o.ReturnPct
		if !o.Applicable {
			a.neutN++
			a.neutSumRet += o.ReturnPct
			return
		}
		a.applicable++
		if o.Hit {
			a.hits++
		}
		net := o.DirectionalReturnPct - 2*fee*100
		a.sumDirNet += net
		if o.Score >= o.Threshold {
			a.bullN++
			a.bullSumNet += net
			if o.Hit {
				a.bullHits++
			}
		} else {
			a.bearN++
			a.bearSumNet += net
			if o.Hit {
				a.bearHits++
			}
		}
	}
	finish := func(a acc) SnapshotStats {
		s := SnapshotStats{
			N: a.n, Applicable: a.applicable, Hits: a.hits,
			BullishN: a.bullN, BullishHits: a.bullHits,
			BearishN: a.bearN, BearishHits: a.bearHits, NeutralN: a.neutN,
		}
		if a.n > 0 {
			s.AvgReturnPct = a.sumRet / float64(a.n)
		}
		if a.applicable > 0 {
			s.HitRate = float64(a.hits) / float64(a.applicable) * 100
			s.AvgDirectionalNetPct = a.sumDirNet / float64(a.applicable)
		}
		if a.bullN > 0 {
			s.BullishAvgNetPct = a.bullSumNet / float64(a.bullN)
		}
		if a.bearN > 0 {
			s.BearishAvgNetPct = a.bearSumNet / float64(a.bearN)
		}
		if a.neutN > 0 {
			s.NeutralAvgReturnPct = a.neutSumRet / float64(a.neutN)
		}
		return s
	}
	var all acc
	bySym := map[string]*acc{}
	for _, o := range outcomes {
		add(&all, o)
		if bySym[o.Symbol] == nil {
			bySym[o.Symbol] = &acc{}
		}
		add(bySym[o.Symbol], o)
	}
	sum.Overall = finish(all)
	for k, v := range bySym {
		sum.BySymbol[k] = finish(*v)
	}
	return sum
}
