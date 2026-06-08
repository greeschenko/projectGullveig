package pnl

type Portfolio struct {
	BaseFree    float64
	BaseLocked  float64
	QuoteFree   float64
	QuoteLocked float64
	Price       float64
}

func CalculateNetWorth(p Portfolio) float64 {
	baseValue := (p.BaseFree + p.BaseLocked) * p.Price
	return baseValue + p.QuoteFree + p.QuoteLocked
}

func CalculateProfit(netWorth, initialCapital float64) float64 {
	return netWorth - initialCapital
}

func CalculateDrawdown(profit, maxProfit float64) float64 {
	if profit >= maxProfit {
		return 0
	}
	return maxProfit - profit
}

func CalculateDrawdownPct(drawdown, maxProfit float64) float64 {
	if maxProfit == 0 {
		return 0
	}
	return (drawdown / maxProfit) * 100
}

func CalculateAllocation(p Portfolio) (basePct, quotePct float64) {
	netWorth := CalculateNetWorth(p)
	if netWorth == 0 {
		return 0, 0
	}
	baseValue := (p.BaseFree + p.BaseLocked) * p.Price
	return (baseValue / netWorth) * 100, (p.QuoteFree + p.QuoteLocked) / netWorth * 100
}
