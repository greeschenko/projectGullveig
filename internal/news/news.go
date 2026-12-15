package news

// Feed is a public RSS/Atom source.
type Feed struct {
	Name string
	URL  string
}

// DefaultFeeds are public crypto news RSS feeds verified to return XML without
// API keys. CoinDesk's feed was returning HTTP 429 at implementation time and is
// intentionally omitted. Override on the CLI with -feeds/URL names.
var DefaultFeeds = []Feed{
	{Name: "Cointelegraph", URL: "https://cointelegraph.com/rss"},
	{Name: "Decrypt", URL: "https://decrypt.co/feed"},
	{Name: "CryptoSlate", URL: "https://cryptoslate.com/feed/"},
	{Name: "TheBlock", URL: "https://www.theblock.co/rss.xml"},
	{Name: "BitcoinMagazine", URL: "https://bitcoinmagazine.com/feed"},
	{Name: "AMBCrypto", URL: "https://ambcrypto.com/feed/"},
	{Name: "BeInCrypto", URL: "https://beincrypto.com/feed/"},
	{Name: "CryptoNews", URL: "https://cryptonews.com/news/feed/"},
}
