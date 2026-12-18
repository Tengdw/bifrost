package longbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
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

func (c *Client) intraday(ctx context.Context, symbol string, openedAt, at time.Time) ([]pricePoint, error) {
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
	if response.Lines == nil {
		return nil, fmt.Errorf("longbridge intraday: missing lines: %w", holdingrequest.DecodeFailure(nil))
	}
	rows := make(minuteRows, len(response.Lines))
	var unreadable, conflicting bool
	for _, raw := range response.Lines {
		start, timed := marketRowTime(raw)
		if !timed {
			unreadable = true
			continue
		}
		end := start.Add(time.Minute)
		if start.Before(openedAt) || end.After(at) || at.Sub(end) > 5*time.Minute {
			continue
		}
		// 网关可将数字编码为字符串，逐行解码以免坏行丢掉其他分钟。
		var line marketRow
		evidence := minuteEvidence{}
		if err := json.Unmarshal(raw, &line); err == nil && start.Unix()%60 == 0 {
			if line.Session.matches(quotev1.TradeSession_NORMAL_TRADE, true) {
				evidence = line.minuteEvidence(line.Price)
			} else {
				conflicting = true
			}
		}
		if !rows.add(start, evidence) {
			unreadable = true
		}
	}
	points := make([]pricePoint, 0, len(rows))
	for start, evidence := range rows {
		if evidence.valid && evidence.price.IsPositive() {
			points = append(points, pricePoint{price: evidence.price, at: start})
		}
	}
	if len(points) == 0 {
		if conflicting {
			return nil, collection.ErrEquitySessionUnverified
		}
		if unreadable {
			return nil, holdingrequest.DecodeFailure(nil)
		}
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
	stampField := snapshot.quote["timestamp"]
	if len(raw) == 0 && len(stampField) == 0 {
		return pricePoint{}, nil
	}
	if bytes.Equal(raw, []byte("null")) {
		return pricePoint{}, fmt.Errorf("longbridge regular snapshot last_done: %w", holdingrequest.DecodeFailure(nil))
	}
	var price decimal.Decimal
	var seconds json.Number
	if err := json.Unmarshal(raw, &price); err != nil {
		return pricePoint{}, fmt.Errorf("longbridge regular snapshot last_done: %w", holdingrequest.DecodeFailure(err))
	}
	if err := json.Unmarshal(stampField, &seconds); err != nil {
		return pricePoint{}, fmt.Errorf("longbridge regular snapshot timestamp: %w", holdingrequest.DecodeFailure(err))
	}
	stamp, err := seconds.Int64()
	if err != nil {
		return pricePoint{}, fmt.Errorf("longbridge regular snapshot timestamp: %w", holdingrequest.DecodeFailure(err))
	}
	if stamp <= 0 || !price.IsPositive() {
		return pricePoint{}, nil
	}
	return pricePoint{price: price, at: time.Unix(stamp, 0).UTC()}, nil
}
