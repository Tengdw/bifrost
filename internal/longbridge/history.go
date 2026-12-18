package longbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"bifrost/internal/collection"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"github.com/shopspring/decimal"
)

type historicalMarketData interface {
	Currency(context.Context, string) (string, error)
	historicalClose(context.Context, string, time.Time, time.Time, string) (decimal.Decimal, error)
	historyCandlesForSession(context.Context, string, time.Time, string, int) ([]json.RawMessage, error)
}

// HistoricalQuote retrieves fresh evidence using the policy in effect at the target.
func (p *Provider) HistoricalQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool, error) {
	if p.ExtendedTradesAt(at) {
		return p.targetQuote(ctx, symbol, at)
	}
	if p == nil || at.IsZero() {
		return collection.Quote{}, false, nil
	}
	client, ok := p.client.(historicalMarketData)
	if !ok || p.newYork == nil || symbol == "" {
		return collection.Quote{}, false, nil
	}
	at = at.In(p.newYork)
	day, ok, err := p.sessionsAt(ctx, at)
	if !ok {
		return collection.Quote{}, false, err
	}
	closedAt := day.previousClose
	inSession := day.regularAt(at)
	if !day.close.IsZero() && !at.Before(day.close) {
		closedAt = day.close
	}
	if inSession {
		if at.Add(-15 * time.Minute).Before(day.open) {
			return collection.Quote{}, false, nil
		}
		closedAt = at
	}
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	security := symbol + ".US"
	currency, err := client.Currency(ctx, security)
	if err != nil || currency != "USD" {
		return collection.Quote{}, false, err
	}
	date := midnight(closedAt)
	start, period, source := date, "DAY", "longbridge-daily-close"
	if inSession {
		start, period, source = at.Add(-15*time.Minute), "FIFTEEN_MINUTE", "longbridge-regular-15m-close"
	}
	price, err := client.historicalClose(ctx, security, date, start, period)
	if err != nil || !price.IsPositive() {
		return collection.Quote{}, false, err
	}
	validBefore := day.closeValidBefore(at)
	if inSession {
		validBefore = day.close
	}
	return collection.Quote{
		ValidBefore: validBefore, Price: price, Source: source, Path: symbol + "/USD", PricedAt: closedAt, ReceivedAt: time.Now().UTC(),
		TradingDay: date.Format(time.DateOnly), MarketOpen: inSession, VerifiedClose: !inSession,
	}, true, nil
}

func historicalMinuteQuote(ctx context.Context, client historicalMarketData, symbol string, window sessionWindow, at, validBefore time.Time) (collection.Quote, bool, error) {
	regular := window.session == collection.EquityRegular
	// Longbridge returns post-market candles only in the all-sessions scope.
	scope, session, source := 100, 2, "longbridge-post-market-1m-close"
	switch window.session {
	case collection.EquityRegular:
		scope, session, source = 0, 0, "longbridge-regular-1m-close"
	case collection.EquityPreMarket:
		session, source = 1, "longbridge-pre-market-1m-close"
	case collection.EquityOvernight:
		session, source = 3, "longbridge-overnight-1m-close"
	}
	bars, err := client.historyCandlesForSession(ctx, symbol+".US", window.day, "ONE_MINUTE", scope)
	receivedAt := time.Now().UTC()
	if err != nil {
		return collection.Quote{}, false, err
	}
	var best pricePoint
	seen := make(map[int64]struct{})
	for _, raw := range bars {
		start, timed := marketRowTime(raw)
		if !timed {
			return collection.Quote{}, false, fmt.Errorf("%w: missing minute time", collection.ErrEquitySessionUnverified)
		}
		end := start.Add(time.Minute)
		if end.After(at) || regular && at.Sub(end) > 5*time.Minute {
			continue
		}
		var bar marketRow
		decodeErr := json.Unmarshal(raw, &bar)
		if !window.contains(start) {
			if bar.Session.matches(quotev1.TradeSession(session), false) && window.sameTradingDay(start) {
				return collection.Quote{}, false, fmt.Errorf("%w: minute outside its session", collection.ErrEquitySessionUnverified)
			}
			continue
		}
		unix := start.Unix()
		if decodeErr != nil || unix%60 != 0 || end.After(window.end) || !bar.Session.matches(quotev1.TradeSession(session), regular) {
			return collection.Quote{}, false, fmt.Errorf("%w: invalid minute evidence", collection.ErrEquitySessionUnverified)
		}
		if _, exists := seen[unix]; exists {
			return collection.Quote{}, false, fmt.Errorf("%w: duplicate minute", collection.ErrEquitySessionUnverified)
		}
		seen[unix] = struct{}{}
		volume, volumeErr := bar.Volume.Int64()
		if volumeErr == nil && volume == 0 {
			continue
		}
		price, priceErr := decimal.NewFromString(bar.Close.String())
		if volumeErr != nil || volume < 0 || priceErr != nil || !price.IsPositive() {
			return collection.Quote{}, false, fmt.Errorf("%w: incomplete minute trade", collection.ErrEquitySessionUnverified)
		}
		if end.After(best.at) {
			best = pricePoint{price: price, at: end}
		}
	}
	if best.at.IsZero() {
		return collection.Quote{}, false, nil
	}
	return collection.Quote{
		Price: best.price, Source: source, Path: symbol + "/USD", PricedAt: best.at, ReceivedAt: receivedAt,
		ValidBefore: validBefore, TradingDay: window.day.Format(time.DateOnly), SourceSession: window.session,
		MarketOpen: regular,
	}, true, nil
}

// The SDK discards the response symbol when it returns history candles.
func (c *Client) historyCandles(ctx context.Context, symbol string, date time.Time, period string) ([]json.RawMessage, error) {
	return c.historyCandlesForSession(ctx, symbol, date, period, 0)
}

func (c *Client) historyCandlesForSession(ctx context.Context, symbol string, date time.Time, period string, session int) ([]json.RawMessage, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}
	const path = "/quote/history-candlesticks"
	request := map[string]any{
		"symbol": symbol, "period": period, "query_type": "QUERY_BY_DATE", "adjust_type": "NO_ADJUST", "trade_session": session,
		"date_request": map[string]string{"start_date": date.Format("20060102"), "end_date": date.Format("20060102")},
	}
	var result struct {
		Symbol       string
		Candlesticks []json.RawMessage
	}
	_, err = marketRequest(ctx, path, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, api.http.Post(ctx, path, request, &result)
	})
	if err != nil {
		return nil, safeQuoteError(err)
	}
	if result.Symbol != symbol {
		return nil, fmt.Errorf("%w: historical candle symbol mismatch", collection.ErrEquitySessionUnverified)
	}
	if result.Candlesticks == nil {
		return nil, fmt.Errorf("%w: missing historical candles", collection.ErrEquitySessionUnverified)
	}
	return result.Candlesticks, nil
}

func (c *Client) historicalClose(ctx context.Context, symbol string, date, start time.Time, period string) (decimal.Decimal, error) {
	candles, err := c.historyCandles(ctx, symbol, date, period)
	if err != nil {
		return decimal.Zero, err
	}
	var price decimal.Decimal
	matched := false
	for _, raw := range candles {
		stamp, timed := marketRowTime(raw)
		if !timed || stamp.Unix() != start.Unix() {
			continue
		}
		var candle marketRow
		if err := json.Unmarshal(raw, &candle); err != nil {
			return decimal.Zero, fmt.Errorf("%w: invalid historical candle", collection.ErrEquitySessionUnverified)
		}
		if !candle.Session.matches(quotev1.TradeSession_NORMAL_TRADE, true) {
			return decimal.Zero, fmt.Errorf("%w: non-regular historical candle", collection.ErrEquitySessionUnverified)
		}
		volume, volumeErr := candle.Volume.Int64()
		closePrice, priceErr := decimal.NewFromString(candle.Close.String())
		if matched || volumeErr != nil || volume <= 0 || priceErr != nil || !closePrice.IsPositive() {
			return decimal.Zero, nil
		}
		matched, price = true, closePrice
	}
	return price, nil
}
