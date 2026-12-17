package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

type historicalMarketData interface {
	Currency(context.Context, string) (string, error)
	historicalClose(context.Context, string, time.Time, time.Time, string) (decimal.Decimal, error)
	historyCandlesForSession(context.Context, string, time.Time, string, int) ([]historicalCandle, error)
}

// HistoricalQuote verifies the USD identity and regular session independently of
// the current quote feed and applies the policy in effect at the target.
func (p *Provider) HistoricalQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool, error) {
	if p == nil || at.IsZero() {
		return collection.Quote{}, false, nil
	}
	client, ok := p.client.(historicalMarketData)
	if !ok || p.newYork == nil || symbol == "" {
		return collection.Quote{}, false, nil
	}
	at = at.In(p.newYork)
	today := midnight(at)
	day, ok, err := p.days.get(ctx, today.Format(time.DateOnly), func() (sessions, bool, error) {
		return p.tradingSessions(ctx, today)
	})
	if !ok {
		return collection.Quote{}, false, err
	}
	if p.ExtendedTradesAt(at) {
		return historicalEquityQuote(ctx, client, symbol, day, at)
	}
	closedAt := day.previousClose
	inSession := !day.open.IsZero() && !at.Before(day.open) && at.Before(day.close)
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

func historicalEquityQuote(ctx context.Context, client historicalMarketData, symbol string, day sessions, at time.Time) (collection.Quote, bool, error) {
	security := symbol + ".US"
	currency, err := client.Currency(ctx, security)
	if err != nil || currency != "USD" {
		return collection.Quote{}, false, err
	}

	if !day.open.IsZero() && !at.Before(day.open) && at.Before(day.close) {
		window := sessionWindow{collection.EquityRegular, day.open, day.close, midnight(at)}
		return historicalMinuteQuote(ctx, client, symbol, window, at, day.close)
	}
	if day.extendedWindow(at).session.IsExtended() {
		// Beijing day-end never occurs during an open extended session.
		return collection.Quote{}, false, nil
	}

	closedAt := day.lastClose(at)
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	validBefore := day.closeValidBefore(at)
	for _, window := range day.priorExtendedWindows(closedAt, at) {
		q, ok, err := historicalMinuteQuote(ctx, client, symbol, window, at, validBefore)
		if err != nil {
			return collection.Quote{}, false, err
		}
		if ok {
			q.EquityFallback = collection.EquityMarketClosed
			return q, true, nil
		}
	}
	date := midnight(closedAt)
	price, err := client.historicalClose(ctx, security, date, date, "DAY")
	if err != nil || !price.IsPositive() {
		return collection.Quote{}, false, err
	}
	return collection.Quote{
		Price: price, Source: "longbridge-daily-close", Path: symbol + "/USD",
		PricedAt: closedAt, ReceivedAt: time.Now().UTC(), ValidBefore: validBefore,
		SourceSession: collection.EquityRegular, TradingDay: date.Format(time.DateOnly),
		VerifiedClose: true, EquityFallback: collection.EquityMarketClosed,
	}, true, nil
}

func historicalMinuteQuote(ctx context.Context, client historicalMarketData, symbol string, window sessionWindow, at, validBefore time.Time) (collection.Quote, bool, error) {
	regular := window.session == collection.EquityRegular
	// Longbridge returns post-market candles only in the all-sessions scope.
	scope, session, source := 100, 2, "longbridge-post-market-1m-close"
	switch window.session {
	case collection.EquityRegular:
		scope, session, source = 0, 0, "longbridge-regular-1m-close"
	case collection.EquityOvernight:
		session, source = 3, "longbridge-overnight-1m-close"
	}
	bars, err := client.historyCandlesForSession(ctx, symbol+".US", window.day, "ONE_MINUTE", scope)
	if err != nil {
		return collection.Quote{}, false, err
	}
	var best pricePoint
	seen := make(map[int64]struct{})
	for _, bar := range bars {
		unix, timeErr := bar.Timestamp.Int64()
		start := time.Unix(unix, 0)
		end := start.Add(time.Minute)
		if timeErr != nil || unix <= 0 || unix%60 != 0 || start.Before(window.start) ||
			end.After(window.end) || end.After(at) {
			continue
		}
		if (bar.Session == nil && !regular) || (bar.Session != nil && *bar.Session != session) {
			continue
		}
		if _, exists := seen[unix]; exists {
			return collection.Quote{}, false, errors.New("longbridge historical candle: duplicate minute")
		}
		seen[unix] = struct{}{}
		volume, volumeErr := bar.Volume.Int64()
		price, priceErr := decimal.NewFromString(bar.Close.String())
		if volumeErr != nil || volume <= 0 || priceErr != nil || !price.IsPositive() ||
			(regular && !validIntradayPrice(price, end, window.start, at)) {
			continue
		}
		if end.After(best.at) {
			best = pricePoint{price: price, at: end}
		}
	}
	if best.at.IsZero() {
		return collection.Quote{}, false, nil
	}
	return collection.Quote{
		Price: best.price, Source: source, Path: symbol + "/USD", PricedAt: best.at, ReceivedAt: time.Now().UTC(),
		ValidBefore: validBefore, TradingDay: window.day.Format(time.DateOnly), SourceSession: window.session,
		MarketOpen: regular,
	}, true, nil
}

type historicalCandle struct {
	Timestamp, Close, Volume json.Number
	Session                  *int `json:"trade_session"`
}

// The SDK discards the response symbol when it returns history candles.
func (c *Client) historyCandles(ctx context.Context, symbol string, date time.Time, period string) ([]historicalCandle, error) {
	return c.historyCandlesForSession(ctx, symbol, date, period, 0)
}

func (c *Client) historyCandlesForSession(ctx context.Context, symbol string, date time.Time, period string, session int) ([]historicalCandle, error) {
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
		Candlesticks []historicalCandle
	}
	_, err = marketRequest(ctx, path, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, api.http.Post(ctx, path, request, &result)
	})
	if err != nil {
		return nil, safeQuoteError(err)
	}
	if result.Symbol != symbol {
		return nil, errors.New("longbridge historical candle: response symbol mismatch")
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
	for _, candle := range candles {
		unix, err := candle.Timestamp.Int64()
		if err != nil || unix != start.Unix() {
			continue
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
