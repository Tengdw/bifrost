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

type sessionWindow struct {
	session collection.EquitySession
	start   time.Time
	end     time.Time
	day     time.Time
}

func (s sessions) extendedWindow(at time.Time) sessionWindow {
	today := midnight(at)
	preOpen := clockHour(today, 4)
	nightOpen := clockHour(today, 20)
	switch {
	case !s.open.IsZero() && !at.Before(preOpen) && at.Before(s.open):
		return sessionWindow{collection.EquityPreMarket, preOpen, s.open, today}
	case !s.close.IsZero() && !at.Before(s.close):
		post := postMarketWindow(s.close)
		if at.Before(post.end) {
			return post
		}
	}
	// 夜盘属于次一纽约交易日。交易日历可排除假日前夜和周末。
	yesterday := today.AddDate(0, 0, -1)
	if !s.open.IsZero() && at.Before(preOpen) && overnightStartDay(yesterday) {
		return sessionWindow{collection.EquityOvernight, clockHour(yesterday, 20), preOpen, today}
	}
	tomorrow := today.AddDate(0, 0, 1)
	if !at.Before(nightOpen) && overnightStartDay(today) && s.nextOpen.Equal(regularOpen(tomorrow)) {
		return sessionWindow{collection.EquityOvernight, nightOpen, clockHour(tomorrow, 4), tomorrow}
	}
	return sessionWindow{}
}

func postMarketWindow(close time.Time) sessionWindow {
	day := midnight(close)
	endHour := 20
	if close.Hour() == 13 {
		endHour = 17
	}
	return sessionWindow{collection.EquityPostMarket, close, clockHour(day, endHour), day}
}

func overnightStartDay(day time.Time) bool {
	return day.Weekday() != time.Friday && day.Weekday() != time.Saturday
}

func clockHour(day time.Time, hour int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
}

type extendedMarketData interface {
	Currency(context.Context, string) (string, error)
	extendedQuotes(context.Context, string) (*quote.SecurityQuote, error)
	latestTradeAt(context.Context, string) (time.Time, error)
}

func (p *Provider) extendedQuote(ctx context.Context, symbol string, day sessions, window sessionWindow, at time.Time) (collection.Quote, bool, error) {
	prices, err := p.sessionQuotes(ctx, symbol, window.day)
	if err != nil {
		return collection.Quote{}, false, err
	}
	point, err := sessionTrade(prices, window, at)
	if err == nil {
		return extendedTradeQuote(symbol, point, window, window.end), true, nil
	}
	if !errors.Is(err, errEmptyExtendedQuote) {
		return collection.Quote{}, false, err
	}
	// 报价零值可能只是占位。仅在该标的的最新逐笔成交早于本时段时确认无成交。
	client := p.client.(extendedMarketData) // sessionQuotes 已验证此来源支持扩展时段。
	latest, err := client.latestTradeAt(ctx, symbol+".US")
	if err != nil {
		return collection.Quote{}, false, err
	}
	if latest.IsZero() || !latest.Before(window.start) {
		return collection.Quote{}, false, collection.ErrEquitySessionUnverified
	}
	q, ok, err := p.priorSessionQuote(ctx, symbol, day, day.lastClose(at), at, prices)
	if err == nil && !ok {
		err = collection.ErrEquitySessionNoTrades
	}
	q.EquityFallback = collection.EquityNoTrades
	return q, ok, err
}

func (p *Provider) sessionQuotes(ctx context.Context, symbol string, day time.Time) (*quote.SecurityQuote, error) {
	client, ok := p.client.(extendedMarketData)
	if !ok {
		return nil, collection.ErrEquitySessionUnverified
	}
	key := securityDay{symbol: symbol + ".US", day: day.Format(time.DateOnly)}
	currency, ok, err := p.currencies.get(ctx, key, func() (string, bool, error) {
		currency, err := client.Currency(ctx, key.symbol)
		return currency, currency != "", err
	})
	if err != nil {
		return nil, err
	}
	if !ok || currency != "USD" {
		return nil, fmt.Errorf("%w: missing USD security", collection.ErrEquitySessionUnverified)
	}
	return client.extendedQuotes(ctx, key.symbol)
}

func (p *Provider) closedMarketQuote(ctx context.Context, symbol string, day sessions, closedAt, at time.Time) (collection.Quote, bool, error) {
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	post := postMarketWindow(closedAt)
	prices, err := p.sessionQuotes(ctx, symbol, post.day)
	if err != nil {
		return collection.Quote{}, false, err
	}
	q, ok, err := p.priorSessionQuote(ctx, symbol, day, closedAt, at, prices)
	q.EquityFallback = collection.EquityMarketClosed
	return q, ok, err
}

func (p *Provider) priorSessionQuote(ctx context.Context, symbol string, day sessions, closedAt, at time.Time, prices *quote.SecurityQuote) (collection.Quote, bool, error) {
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	validBefore := day.closeValidBefore(at)
	nextOpen := day.nextOpen
	if !day.open.IsZero() && at.Before(day.open) {
		nextOpen = day.open
	}
	if !nextOpen.IsZero() {
		nextDay := midnight(nextOpen)
		prevDay := nextDay.AddDate(0, 0, -1)
		overnight := sessionWindow{collection.EquityOvernight, clockHour(prevDay, 20), clockHour(nextDay, 4), nextDay}
		if overnightStartDay(prevDay) && overnight.start.After(closedAt) && !at.Before(overnight.end) {
			if point, err := sessionTrade(prices, overnight, at); err == nil {
				return extendedTradeQuote(symbol, point, overnight, validBefore), true, nil
			}
		}
	}
	post := postMarketWindow(closedAt)
	if !at.Before(post.end) {
		if point, err := sessionTrade(prices, post, at); err == nil {
			return extendedTradeQuote(symbol, point, post, validBefore), true, nil
		}
	}
	q, ok, err := p.closeQuote(ctx, symbol, closedAt)
	if ok {
		q.ValidBefore, q.SourceSession = validBefore, collection.EquityRegular
	}
	return q, ok, err
}

func extendedTradeQuote(symbol string, point pricePoint, window sessionWindow, validBefore time.Time) collection.Quote {
	source := map[collection.EquitySession]string{
		collection.EquityPreMarket:  "longbridge-pre-market-quote",
		collection.EquityPostMarket: "longbridge-post-market-quote",
		collection.EquityOvernight:  "longbridge-overnight-quote",
	}[window.session]
	return collection.Quote{
		Price: point.price, Source: source, Path: symbol + "/USD", PricedAt: point.at,
		ReceivedAt: time.Now().UTC(), TradingDay: window.day.Format(time.DateOnly), SourceSession: window.session,
		ValidBefore: validBefore,
	}
}

func (c *Client) extendedQuotes(ctx context.Context, symbol string) (*quote.SecurityQuote, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}
	quotes, err := marketRequest(ctx, "/quote/quote", func(ctx context.Context) ([]*quote.SecurityQuote, error) {
		return api.Quote(ctx, []string{symbol})
	})
	if err != nil {
		return nil, fmt.Errorf("longbridge extended quote: %w", safeQuoteError(err))
	}
	if len(quotes) != 1 || quotes[0] == nil || quotes[0].Symbol != symbol ||
		quotes[0].TradeStatus != quote.TradeStatus(quotev1.TradeStatus_NORMAL) {
		return nil, fmt.Errorf("%w: symbol or trading status", collection.ErrEquitySessionUnverified)
	}
	return quotes[0], nil
}

var errEmptyExtendedQuote = errors.New("Longbridge extended session empty quote")

func sessionTrade(q *quote.SecurityQuote, window sessionWindow, at time.Time) (pricePoint, error) {
	point := map[collection.EquitySession]*quote.PrePostQuote{
		collection.EquityPreMarket:  q.PreMarketQuote,
		collection.EquityPostMarket: q.PostMarketQuote,
		collection.EquityOvernight:  q.OverNightQuote,
	}[window.session]
	if point == nil || point.LastDone == nil {
		return pricePoint{}, fmt.Errorf("%w: requested session unavailable", collection.ErrEquitySessionUnverified)
	}
	if point.Timestamp == 0 && point.Volume == 0 && point.LastDone.IsZero() {
		return pricePoint{}, errEmptyExtendedQuote
	}
	if point.Timestamp <= 0 || point.Volume <= 0 || !point.LastDone.IsPositive() {
		return pricePoint{}, fmt.Errorf("%w: invalid trade evidence", collection.ErrEquitySessionUnverified)
	}
	tradedAt := time.Unix(point.Timestamp, 0).UTC()
	if tradedAt.Before(window.start) || !tradedAt.Before(window.end) || tradedAt.Add(time.Second).After(at) {
		return pricePoint{}, fmt.Errorf("%w: trade outside eligible time window", collection.ErrEquitySessionUnverified)
	}
	return pricePoint{price: *point.LastDone, at: tradedAt}, nil
}

// latestTradeAt checks the symbol in the raw response. The SDK returns the
// trades alone and discards the response symbol.
func (c *Client) latestTradeAt(ctx context.Context, symbol string) (time.Time, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return time.Time{}, err
	}
	const path = "/quote/trades"
	request := map[string]any{"symbol": symbol, "count": 1}
	var result struct {
		Symbol string
		Trades []struct {
			Timestamp, Volume, Price json.Number
		}
	}
	_, err = marketRequest(ctx, path, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, api.http.Post(ctx, path, request, &result)
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("longbridge latest trade: %w", safeQuoteError(err))
	}
	if result.Symbol != symbol || len(result.Trades) != 1 {
		return time.Time{}, fmt.Errorf("%w: missing or mismatched latest trade", collection.ErrEquitySessionUnverified)
	}
	trade := result.Trades[0]
	timestamp, timestampErr := trade.Timestamp.Int64()
	volume, volumeErr := trade.Volume.Int64()
	price, priceErr := decimal.NewFromString(trade.Price.String())
	if timestampErr != nil || timestamp <= 0 || volumeErr != nil || volume <= 0 || priceErr != nil || !price.IsPositive() {
		return time.Time{}, fmt.Errorf("%w: invalid latest trade", collection.ErrEquitySessionUnverified)
	}
	return time.Unix(timestamp, 0).UTC(), nil
}
