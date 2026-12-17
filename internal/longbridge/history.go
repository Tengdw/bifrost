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
}

// HistoricalQuote verifies the USD identity and regular session independently of
// the current quote feed. An open session requires the exact completed 15m bar.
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
	extended := p.extendedTradesAt(at)
	if extended && day.extendedWindow(at).session.IsExtended() {
		// 日 K 不能作为开放扩展时段的历史成交证据。
		return collection.Quote{}, false, nil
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
	var sourceSession collection.EquitySession
	if extended {
		sourceSession = collection.EquityRegular
	}
	return collection.Quote{
		SourceSession: sourceSession,
		ValidBefore:   validBefore, Price: price, Source: source, Path: symbol + "/USD", PricedAt: closedAt, ReceivedAt: time.Now().UTC(),
		TradingDay: date.Format(time.DateOnly), MarketOpen: inSession, VerifiedClose: !inSession,
	}, true, nil
}

type historicalCandle struct {
	Timestamp, Close, Volume json.Number
}

// The SDK discards the response symbol when it returns history candles.
func (c *Client) historyCandles(ctx context.Context, symbol string, date time.Time, period string) ([]historicalCandle, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}
	const path = "/quote/history-candlesticks"
	request := map[string]any{
		"symbol": symbol, "period": period, "query_type": "QUERY_BY_DATE", "adjust_type": "NO_ADJUST", "trade_session": 0,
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
