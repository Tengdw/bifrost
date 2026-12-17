package okx

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

// LoadUSDTQuotes reads one unsigned spot ticker snapshot for the batch.
func LoadUSDTQuotes(ctx context.Context, client *http.Client) (map[string]collection.Quote, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var tickers []struct {
		InstType, InstID, BidPx, AskPx, BidSz, AskSz, Ts string
	}
	if err := readPublicData(ctx, &public, "/api/v5/market/tickers", url.Values{"instType": {"SPOT"}}, &tickers); err != nil {
		return nil, err
	}
	receivedAt := time.Now().UTC()
	quotes := make(map[string]collection.Quote)
	for _, ticker := range tickers {
		base, quote, ok := strings.Cut(ticker.InstID, "-")
		if !ok || base == "" || quote != "USDT" || ticker.InstType != "SPOT" {
			continue
		}
		bid, bidErr := decimal.NewFromString(ticker.BidPx)
		ask, askErr := decimal.NewFromString(ticker.AskPx)
		bidSize, bidSizeErr := decimal.NewFromString(ticker.BidSz)
		askSize, askSizeErr := decimal.NewFromString(ticker.AskSz)
		ms, timeErr := strconv.ParseInt(ticker.Ts, 10, 64)
		if bidErr != nil || askErr != nil || !bid.IsPositive() || !ask.IsPositive() || bid.GreaterThan(ask) ||
			bidSizeErr != nil || askSizeErr != nil || !bidSize.IsPositive() || !askSize.IsPositive() || timeErr != nil || ms <= 0 {
			continue
		}
		quotes[base] = collection.Quote{Price: bid.Add(ask).Mul(decimal.New(5, -1)), Source: "OKX Spot book midpoint", Path: base + "/USDT", PricedAt: time.UnixMilli(ms).UTC(), ReceivedAt: receivedAt}
	}
	return quotes, nil
}
