package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/collection"
	"github.com/longbridge/openapi-go/quote"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"github.com/shopspring/decimal"
)

type pricePoint struct {
	price      decimal.Decimal
	at         time.Time
	receivedAt time.Time
	fromTrades bool
}

func (c *Client) Currency(ctx context.Context, symbol string) (string, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return "", err
	}
	infos, err := marketRequest(ctx, "/quote/static-info", func(ctx context.Context) ([]*quote.StaticInfo, error) {
		return api.StaticInfo(ctx, []string{symbol})
	})
	if err != nil {
		return "", fmt.Errorf("longbridge static info: %w", safeQuoteError(err))
	}
	if len(infos) != 1 || infos[0] == nil || infos[0].Symbol != symbol || infos[0].Currency == "" {
		return "", errors.New("longbridge static info: missing matching symbol or currency")
	}
	return infos[0].Currency, nil
}

func (c *Client) Intraday(ctx context.Context, symbol string) ([]pricePoint, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}
	// SDK 的 Intraday 只返回分时行，保留 HTTP 响应标的以核对身份。
	var response struct {
		Symbol string
		Lines  []json.RawMessage
	}
	_, err = marketRequest(ctx, "/quote/intraday", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, api.http.Post(ctx, "/quote/intraday", map[string]string{"symbol": symbol}, &response)
	})
	if err != nil {
		return nil, fmt.Errorf("longbridge intraday: %w", safeQuoteError(err))
	}
	if response.Symbol != symbol {
		return nil, errors.New("longbridge intraday: response symbol mismatch")
	}
	points := make([]pricePoint, 0, len(response.Lines))
	for _, raw := range response.Lines {
		// 网关可将数字编码为字符串，逐行解码以免坏行丢掉其他分钟。
		var line marketRow
		if err := json.Unmarshal(raw, &line); err != nil {
			continue
		}
		if !line.Session.matches(quotev1.TradeSession_NORMAL_TRADE, true) {
			continue
		}
		seconds, timeErr := line.Timestamp.Int64()
		volume, volumeErr := line.Volume.Int64()
		price, priceErr := decimal.NewFromString(line.Price.String())
		if timeErr != nil || seconds <= 0 || seconds%60 != 0 || volumeErr != nil || volume <= 0 ||
			priceErr != nil || !price.IsPositive() {
			continue
		}
		points = append(points, pricePoint{price: price, at: time.Unix(seconds, 0).UTC()})
	}
	return points, nil
}

func (c *Client) LatestPrice(ctx context.Context, symbol string) (pricePoint, error) {
	snapshot, err := c.quoteSnapshot(ctx, symbol)
	if err != nil {
		return pricePoint{}, err
	}
	if !snapshot.quote.tradeSession().matches(quotev1.TradeSession_NORMAL_TRADE, true) {
		return pricePoint{}, fmt.Errorf("%w: invalid regular snapshot session", collection.ErrEquitySessionUnverified)
	}
	raw, err := snapshot.quote.field("last_done", "lastDone")
	if err != nil {
		return pricePoint{}, err
	}
	var price decimal.Decimal
	var seconds json.Number
	if json.Unmarshal(raw, &price) != nil || json.Unmarshal(snapshot.quote["timestamp"], &seconds) != nil {
		return pricePoint{}, nil
	}
	stamp, err := seconds.Int64()
	if err != nil || stamp <= 0 || !price.IsPositive() {
		return pricePoint{}, nil
	}
	return pricePoint{price: price, at: time.Unix(stamp, 0).UTC()}, nil
}
