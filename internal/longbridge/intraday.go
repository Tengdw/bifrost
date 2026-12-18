package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
		var line struct {
			Price, Timestamp, Volume json.Number
			Session                  *quotev1.TradeSession `json:"trade_session"`
		}
		if err := json.Unmarshal(raw, &line); err != nil {
			continue
		}
		if line.Session != nil && *line.Session != quotev1.TradeSession_NORMAL_TRADE {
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
	api, err := c.quoteContext(ctx)
	if err != nil {
		return pricePoint{}, err
	}
	quotes, err := marketRequest(ctx, "/quote/quotes", func(ctx context.Context) ([]*quote.SecurityQuote, error) {
		return api.Quote(ctx, []string{symbol})
	})
	if err != nil {
		return pricePoint{}, fmt.Errorf("longbridge quote: %w", safeQuoteError(err))
	}
	if len(quotes) != 1 || quotes[0] == nil || quotes[0].Symbol != symbol {
		return pricePoint{}, errors.New("longbridge quote: response symbol mismatch")
	}
	q := quotes[0]
	// 美股常规报价在顶层，延长时段由独立字段返回。
	if q.TradeStatus != quote.TradeStatus(quotev1.TradeStatus_NORMAL) ||
		q.Timestamp <= 0 || q.LastDone == nil || !q.LastDone.IsPositive() {
		return pricePoint{}, nil
	}
	return pricePoint{price: *q.LastDone, at: time.Unix(q.Timestamp, 0).UTC()}, nil
}
