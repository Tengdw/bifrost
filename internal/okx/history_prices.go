package okx

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/okxapi"

	"github.com/shopspring/decimal"
)

const historyCandlesPath = "/api/v5/market/history-candles"

// HistoricalUSDTClose accepts only the exact, confirmed, traded spot candle.
func HistoricalUSDTClose(ctx context.Context, client *http.Client, asset string, at time.Time) (*collection.Quote, error) {
	if asset == "" || strings.ContainsFunc(asset, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') }) {
		return nil, nil
	}
	start := strconv.FormatInt(at.Add(-15*time.Minute).UnixMilli(), 10)
	query := url.Values{"instId": {asset + "-USDT"}, "bar": {"15m"}, "limit": {"1"},
		"after": {strconv.FormatInt(at.UnixMilli(), 10)}}
	scope := holdingrequest.OKXScope(strings.TrimPrefix(okxapi.DefaultBaseURL, "https://"))
	ctx = holdingrequest.WithEndpoint(ctx, historyCandlesPath, "")
	ctx = holdingrequest.WithQuotas(ctx, holdingrequest.Quota{
		Key: "ip:" + historyCandlesPath, Window: 2 * time.Second, Limit: 20, Reserved: 4, Cost: 1,
	})
	var rows [][]string
	err := holdingrequest.Do(ctx, scope, historyCandlesPath, nil, func(ctx context.Context) error {
		return readPublicData(ctx, client, historyCandlesPath, query, &rows)
	})
	if err != nil || len(rows) != 1 || len(rows[0]) != 9 {
		return nil, err
	}
	bar := rows[0]
	price, priceErr := decimal.NewFromString(bar[4])
	if bar[0] != start || bar[8] != "1" || !positiveHistoricalVolume(bar[5]) || priceErr != nil || !price.IsPositive() {
		return nil, nil
	}
	return &collection.Quote{Price: price, Source: "OKX Spot 15m close", Path: asset + "/USDT",
		PricedAt: at, ReceivedAt: time.Now().UTC()}, nil
}

func positiveHistoricalVolume(raw string) bool {
	volume, err := decimal.NewFromString(raw)
	return err == nil && volume.IsPositive()
}
