package utils

import "strings"

var knownQuoteAssets = []string{
	"USDT", "BUSD", "USDC", "BTC", "ETH", "BNB", "TUSD", "FDUSD", "DAI", "TRY",
}

// ParsePair розбиває символ пари типу BTCUSDT на базову та котирувану валюту
func ParsePair(pair string) (baseAsset string, quoteAsset string) {
	for _, quote := range knownQuoteAssets {
		if strings.HasSuffix(pair, quote) {
			base := strings.TrimSuffix(pair, quote)
			return base, quote
		}
	}
	return pair, "" // fallback
}
