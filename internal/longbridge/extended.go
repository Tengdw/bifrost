package longbridge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/collection"
	"github.com/longbridge/openapi-go/quote"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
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
		postEnd := nightOpen
		if s.close.Hour() == 13 {
			postEnd = clockHour(today, 17)
		}
		if at.Before(postEnd) {
			return sessionWindow{collection.EquityPostMarket, s.close, postEnd, today}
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

func overnightStartDay(day time.Time) bool {
	return day.Weekday() != time.Friday && day.Weekday() != time.Saturday
}

func clockHour(day time.Time, hour int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
}

type extendedMarketData interface {
	Currency(context.Context, string) (string, error)
	extendedTrade(context.Context, string, collection.EquitySession) (pricePoint, error)
}

func (p *Provider) extendedQuote(ctx context.Context, symbol string, window sessionWindow, at time.Time) (collection.Quote, bool, error) {
	client, ok := p.client.(extendedMarketData)
	if !ok {
		return collection.Quote{}, false, errors.New("Longbridge extended quotes unavailable")
	}
	tradingDay := window.day.Format(time.DateOnly)
	key := securityDay{symbol: symbol + ".US", day: tradingDay}
	currency, ok, err := p.currencies.get(ctx, key, func() (string, bool, error) {
		currency, err := client.Currency(ctx, key.symbol)
		return currency, currency != "", err
	})
	if err != nil {
		return collection.Quote{}, false, err
	}
	if !ok || currency != "USD" {
		return collection.Quote{}, false, errors.New("Longbridge extended quote requires verified USD security")
	}
	point, err := client.extendedTrade(ctx, key.symbol, window.session)
	if err != nil {
		return collection.Quote{}, false, err
	}
	if point.at.Before(window.start) || !point.at.Before(window.end) || point.at.Add(time.Second).After(at) {
		return collection.Quote{}, false, errors.New("Longbridge extended trade outside eligible time window")
	}
	source := map[collection.EquitySession]string{
		collection.EquityPreMarket:  "longbridge-pre-market-quote",
		collection.EquityPostMarket: "longbridge-post-market-quote",
		collection.EquityOvernight:  "longbridge-overnight-quote",
	}[window.session]
	return collection.Quote{
		Price: point.price, Source: source, Path: symbol + "/USD", PricedAt: point.at,
		ReceivedAt: time.Now().UTC(), TradingDay: tradingDay, SourceSession: window.session,
		ValidBefore: window.end,
	}, true, nil
}

func (c *Client) extendedTrade(ctx context.Context, symbol string, session collection.EquitySession) (pricePoint, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return pricePoint{}, err
	}
	quotes, err := marketRequest(ctx, "/quote/quote", func(ctx context.Context) ([]*quote.SecurityQuote, error) {
		return api.Quote(ctx, []string{symbol})
	})
	if err != nil {
		return pricePoint{}, fmt.Errorf("longbridge extended quote: %w", safeQuoteError(err))
	}
	if len(quotes) != 1 || quotes[0] == nil || quotes[0].Symbol != symbol ||
		quotes[0].TradeStatus != quote.TradeStatus(quotev1.TradeStatus_NORMAL) {
		return pricePoint{}, errors.New("longbridge extended quote: unverified symbol or trading status")
	}
	q := quotes[0]
	point := map[collection.EquitySession]*quote.PrePostQuote{
		collection.EquityPreMarket:  q.PreMarketQuote,
		collection.EquityPostMarket: q.PostMarketQuote,
		collection.EquityOvernight:  q.OverNightQuote,
	}[session]
	if point == nil || point.LastDone == nil {
		return pricePoint{}, errors.New("longbridge extended quote: requested session unavailable")
	}
	if point.Timestamp <= 0 || point.Volume <= 0 || !point.LastDone.IsPositive() {
		return pricePoint{}, errors.New("longbridge extended quote: invalid trade evidence")
	}
	return pricePoint{price: *point.LastDone, at: time.Unix(point.Timestamp, 0).UTC()}, nil
}
