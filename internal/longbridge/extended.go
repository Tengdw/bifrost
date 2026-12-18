package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/collection"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"github.com/shopspring/decimal"
)

type sessionWindow struct {
	session collection.EquitySession
	start   time.Time
	end     time.Time
	day     time.Time
}

func (w sessionWindow) contains(at time.Time) bool {
	return !at.Before(w.start) && at.Before(w.end)
}

func (w sessionWindow) sameTradingDay(at time.Time) bool {
	at = at.In(w.day.Location())
	day := midnight(at)
	if w.session == collection.EquityOvernight && at.Hour() >= 20 {
		day = day.AddDate(0, 0, 1)
	}
	return day.Equal(w.day)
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
	extendedQuotes(context.Context, string) (sessionSnapshot, error)
	recentTrades(context.Context, string, int) ([]sessionTick, error)
}

func (p *Provider) extendedQuote(ctx context.Context, symbol string, day sessions, window sessionWindow, at time.Time) (collection.Quote, bool, error) {
	if err := p.verifyUSD(ctx, symbol, window.day); err != nil {
		return collection.Quote{}, false, err
	}
	_, supportsHistory := p.client.(historicalMarketData)
	checkMinute := supportsHistory && !at.Before(window.start.Add(time.Minute))
	sources := 2
	if checkMinute {
		sources++
	}
	planMarketSources(ctx, sources, checkMinute)
	prices, quoteErr := p.extendedSnapshot(ctx, symbol)
	var point pricePoint
	snapshotErr := quoteErr
	if quoteErr == nil {
		point, snapshotErr = sessionTrade(prices, window, at)
	}
	checkMinute = checkMinute && point.at.Before(at.Truncate(time.Minute))
	if checkMinute {
		planMarketSources(ctx, 2, true)
	} else {
		planMarketSources(ctx, 1, false)
	}
	trades, tradesErr := p.sessionTrades(ctx, symbol)
	if latest := latestSessionTick(trades, window, at); latest.at.After(point.at) {
		point = latest
	}
	planMarketSources(ctx, 1, false)
	q, ok, minuteErr := p.extensionPrice(ctx, symbol, window, at, window.end, point)
	if ok {
		return q, true, nil
	}
	if !errors.Is(snapshotErr, errEmptyExtendedQuote) && !errors.Is(snapshotErr, errFutureExtendedTrade) {
		if errors.Is(snapshotErr, errUnavailableExtendedQuote) {
			snapshotErr = collection.ErrEquitySessionUnverified
		}
		return collection.Quote{}, false, errors.Join(snapshotErr, tradesErr, minuteErr)
	}
	if err := errors.Join(tradesErr, minuteErr); err != nil {
		return collection.Quote{}, false, err
	}
	// 快照可能是在目标之后才更新。逐笔必须覆盖时段起点，才能确认目标前无成交。
	coversStart := false
	for _, tick := range trades {
		if tick.at.Before(window.start) {
			coversStart = true
		}
		if tick.conflicts(window, at) {
			return collection.Quote{}, false, collection.ErrEquitySessionUnverified
		}
	}
	if !coversStart {
		return collection.Quote{}, false, collection.ErrEquitySessionUnverified
	}
	q, ok, err := p.priorSessionQuote(ctx, symbol, day, day.lastClose(at), at, prices, trades, collection.EquityNoTrades, nil)
	if err == nil && !ok {
		err = collection.ErrEquitySessionNoTrades
	}
	return q, ok, err
}

func (p *Provider) verifyUSD(ctx context.Context, symbol string, day time.Time) error {
	client, ok := p.client.(interface {
		Currency(context.Context, string) (string, error)
	})
	if !ok {
		return collection.ErrEquitySessionUnverified
	}
	key := securityDay{symbol: symbol + ".US", day: day.Format(time.DateOnly)}
	currency, found, err := p.currencies.get(ctx, key, func() (string, bool, error) {
		currency, err := client.Currency(ctx, key.symbol)
		return currency, currency != "", err
	})
	if err != nil {
		return err
	}
	if !found || currency != "USD" {
		return fmt.Errorf("%w: missing USD security", collection.ErrEquitySessionUnverified)
	}
	return nil
}

func (p *Provider) extendedSnapshot(ctx context.Context, symbol string) (sessionSnapshot, error) {
	if client, ok := p.client.(extendedMarketData); ok {
		return client.extendedQuotes(ctx, symbol+".US")
	}
	return sessionSnapshot{}, nil
}

func (p *Provider) sessionTrades(ctx context.Context, symbol string) ([]sessionTick, error) {
	if client, ok := p.client.(extendedMarketData); ok {
		return client.recentTrades(ctx, symbol+".US", maxRecentTrades)
	}
	return nil, nil
}

func (p *Provider) closedMarketQuote(ctx context.Context, symbol string, day sessions, closedAt, at time.Time) (collection.Quote, bool, error) {
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	if err := p.verifyUSD(ctx, symbol, midnight(closedAt)); err != nil {
		return collection.Quote{}, false, err
	}
	_, supportsHistory := p.client.(historicalMarketData)
	hasPriorMinute := supportsHistory && len(day.priorExtendedWindows(closedAt, at)) != 0
	sources := 2
	if hasPriorMinute {
		sources++
	}
	planMarketSources(ctx, sources, hasPriorMinute)
	prices, snapshotErr := p.extendedSnapshot(ctx, symbol)
	trades, tradesErr := p.sessionTrades(ctx, symbol)
	return p.priorSessionQuote(ctx, symbol, day, closedAt, at, prices, trades, collection.EquityMarketClosed, errors.Join(snapshotErr, tradesErr))
}

// priorExtendedWindows lists completed extensions since the last regular close, newest first.
func (day sessions) priorExtendedWindows(closedAt, at time.Time) []sessionWindow {
	var windows []sessionWindow
	nextOpen := day.nextOpen
	if !day.open.IsZero() && at.Before(day.open) {
		nextOpen = day.open
	}
	if !nextOpen.IsZero() {
		nextDay := midnight(nextOpen)
		prevDay := nextDay.AddDate(0, 0, -1)
		overnight := sessionWindow{collection.EquityOvernight, clockHour(prevDay, 20), clockHour(nextDay, 4), nextDay}
		if overnightStartDay(prevDay) && overnight.start.After(closedAt) && !at.Before(overnight.end) {
			windows = append(windows, overnight)
		}
	}
	post := postMarketWindow(closedAt)
	if !at.Before(post.end) {
		windows = append(windows, post)
	}
	return windows
}

func (p *Provider) priorSessionQuote(ctx context.Context, symbol string, day sessions, closedAt, at time.Time, prices sessionSnapshot, trades []sessionTick, fallback collection.EquityFallback, sourceErr error) (collection.Quote, bool, error) {
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}
	validBefore := day.closeValidBefore(at)
	windows := day.priorExtendedWindows(closedAt, at)
	for i, window := range windows {
		planMarketSources(ctx, len(windows)-i+1, false)
		point, verificationErr := priorSessionTrade(prices, window, at, trades)
		q, found, err := p.extensionPrice(ctx, symbol, window, at, validBefore, point)
		if found {
			q.EquityFallback = fallback
			return q, true, nil
		}
		// A missing newer window cannot be covered by a trade in an older one.
		if err := errors.Join(sourceErr, verificationErr, err); err != nil {
			return collection.Quote{}, false, err
		}
	}
	if sourceErr != nil {
		return collection.Quote{}, false, sourceErr
	}
	planMarketSources(ctx, 1, false)
	q, ok, err := p.closeQuote(ctx, symbol, closedAt)
	if ok {
		q.ValidBefore, q.SourceSession, q.EquityFallback = validBefore, collection.EquityRegular, fallback
	}
	return q, ok, err
}

// extensionPrice compares a verified trade with the last complete minute in
// the same window. If both describe the same price in that minute, keep the
// precise trade time.
func (p *Provider) extensionPrice(ctx context.Context, symbol string, window sessionWindow, at, validBefore time.Time, trade pricePoint) (collection.Quote, bool, error) {
	lastEnd := at.Truncate(time.Minute)
	if window.end.Before(lastEnd) {
		lastEnd = window.end
	}
	var minuteErr error
	if history, ok := p.client.(historicalMarketData); ok && !lastEnd.Before(window.start.Add(time.Minute)) && trade.at.Before(lastEnd) {
		minute, found, err := historicalMinuteQuote(ctx, history, symbol, window, at, validBefore)
		minuteErr = err
		if found && (trade.at.Before(minute.PricedAt.Add(-time.Minute)) ||
			(trade.at.Before(minute.PricedAt) && !trade.price.Equal(minute.Price))) {
			return minute, true, nil
		}
	}
	if trade.at.IsZero() {
		return collection.Quote{}, false, minuteErr
	}
	return extendedTradeQuote(symbol, trade, window, validBefore), true, nil
}

const maxRecentTrades = 1000

func latestSessionTick(trades []sessionTick, window sessionWindow, at time.Time) pricePoint {
	var latest pricePoint
	for _, tick := range trades {
		if tick.matches(window) && !tick.at.Add(time.Second).After(at) && tick.at.After(latest.at) {
			latest = tick.pricePoint
			latest.fromTrades = true
		}
	}
	return latest
}

func priorSessionTrade(prices sessionSnapshot, window sessionWindow, at time.Time, trades []sessionTick) (pricePoint, error) {
	point, err := sessionTrade(prices, window, at)
	if tick := latestSessionTick(trades, window, at); tick.at.After(point.at) {
		return tick, nil
	}
	coversStart := false
	for _, tick := range trades {
		if tick.conflicts(window, at) {
			return point, collection.ErrEquitySessionUnverified
		}
		coversStart = coversStart || tick.at.Before(window.start)
	}
	// A complete trade window can establish absence when the snapshot is
	// unavailable. Malformed evidence of a possible trade still needs a price.
	if err == nil || coversStart && (errors.Is(err, errEmptyExtendedQuote) || errors.Is(err, errUnavailableExtendedQuote)) {
		return point, nil
	}
	return point, errors.Join(collection.ErrEquitySessionUnverified, err)
}

func extendedTradeQuote(symbol string, point pricePoint, window sessionWindow, validBefore time.Time) collection.Quote {
	session := map[collection.EquitySession]string{
		collection.EquityPreMarket:  "pre-market",
		collection.EquityPostMarket: "post-market",
		collection.EquityOvernight:  "overnight",
	}[window.session]
	kind := "quote"
	if point.fromTrades {
		kind = "trade"
	}
	source := "longbridge-" + session + "-" + kind
	return collection.Quote{
		Price: point.price, Source: source, Path: symbol + "/USD", PricedAt: point.at,
		ReceivedAt: point.receivedAt, TradingDay: window.day.Format(time.DateOnly), SourceSession: window.session,
		ValidBefore: validBefore,
	}
}

type sessionSnapshot struct {
	quote      *extendedSecurityQuote
	receivedAt time.Time
}

type extendedSecurityQuote struct {
	Symbol          string
	TradeStatus     json.RawMessage
	PreMarketQuote  json.RawMessage
	PostMarketQuote json.RawMessage
	OverNightQuote  json.RawMessage
}

type quoteFields map[string]json.RawMessage

// field accepts both spellings used by the SDK's ProtoJSON decoder, keeping
// omitted fields distinguishable from explicitly provided zero values.
func (fields quoteFields) field(protoName, jsonName string) json.RawMessage {
	if field, ok := fields[protoName]; ok {
		return field
	}
	return fields[jsonName]
}

func (q *extendedSecurityQuote) UnmarshalJSON(data []byte) error {
	var fields quoteFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if raw := fields["symbol"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &q.Symbol); err != nil {
			return err
		}
	}
	q.TradeStatus = fields.field("trade_status", "tradeStatus")
	q.PreMarketQuote = fields.field("pre_market_quote", "preMarketQuote")
	q.PostMarketQuote = fields.field("post_market_quote", "postMarketQuote")
	q.OverNightQuote = fields.field("over_night_quote", "overNightQuote")
	return nil
}

func normalExtendedTradeStatus(status json.RawMessage) bool {
	switch string(status) {
	case "", "null", "0", `"0"`, `"NORMAL"`:
		return true
	default:
		return false
	}
}

func (c *Client) extendedQuotes(ctx context.Context, symbol string) (sessionSnapshot, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return sessionSnapshot{}, err
	}
	// Decode each extended session separately to preserve missing fields.
	const path = "/quote/quotes"
	response, err := marketRequest(ctx, path, func(ctx context.Context) (quoteFields, error) {
		var fields quoteFields
		err := api.http.Post(ctx, path, map[string][]string{"symbol": {symbol}}, &fields)
		return fields, err
	})
	receivedAt := time.Now().UTC()
	if err != nil {
		return sessionSnapshot{}, fmt.Errorf("longbridge extended quote: %w", safeQuoteError(err))
	}
	var quotes []*extendedSecurityQuote
	if err := json.Unmarshal(response.field("secu_quote", "secuQuote"), &quotes); err != nil ||
		len(quotes) != 1 || quotes[0] == nil || quotes[0].Symbol != symbol || !normalExtendedTradeStatus(quotes[0].TradeStatus) {
		return sessionSnapshot{}, fmt.Errorf("%w: symbol or trading status", collection.ErrEquitySessionUnverified)
	}
	return sessionSnapshot{quote: quotes[0], receivedAt: receivedAt}, nil
}

var (
	errEmptyExtendedQuote       = errors.New("Longbridge extended session empty quote")
	errUnavailableExtendedQuote = errors.New("Longbridge extended session snapshot unavailable")
	errFutureExtendedTrade      = errors.New("Longbridge extended trade after target")
)

func sessionTrade(snapshot sessionSnapshot, window sessionWindow, at time.Time) (pricePoint, error) {
	q := snapshot.quote
	if q == nil {
		return pricePoint{}, errUnavailableExtendedQuote
	}
	raw := map[collection.EquitySession]json.RawMessage{
		collection.EquityPreMarket:  q.PreMarketQuote,
		collection.EquityPostMarket: q.PostMarketQuote,
		collection.EquityOvernight:  q.OverNightQuote,
	}[window.session]
	if len(raw) == 0 {
		return pricePoint{}, errUnavailableExtendedQuote
	}
	var fields quoteFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return pricePoint{}, fmt.Errorf("%w: invalid session snapshot", collection.ErrEquitySessionUnverified)
	}
	if fields == nil {
		return pricePoint{}, errUnavailableExtendedQuote
	}
	var lastDone decimal.Decimal
	var timestampValue, volumeValue json.Number
	priceField := fields.field("last_done", "lastDone")
	if len(priceField) == 0 || string(priceField) == "null" ||
		json.Unmarshal(priceField, &lastDone) != nil ||
		json.Unmarshal(fields["timestamp"], &timestampValue) != nil ||
		json.Unmarshal(fields["volume"], &volumeValue) != nil {
		return pricePoint{}, fmt.Errorf("%w: incomplete session snapshot", collection.ErrEquitySessionUnverified)
	}
	timestamp, timeErr := timestampValue.Int64()
	volume, volumeErr := volumeValue.Int64()
	if timeErr != nil || volumeErr != nil {
		return pricePoint{}, fmt.Errorf("%w: incomplete session snapshot", collection.ErrEquitySessionUnverified)
	}
	if timestamp == 0 && volume == 0 && lastDone.IsZero() {
		return pricePoint{}, errEmptyExtendedQuote
	}
	if timestamp <= 0 || volume <= 0 || !lastDone.IsPositive() {
		return pricePoint{}, fmt.Errorf("%w: invalid trade evidence", collection.ErrEquitySessionUnverified)
	}
	tradedAt := time.Unix(timestamp, 0).UTC()
	if !window.contains(tradedAt) {
		if window.sameTradingDay(tradedAt) {
			return pricePoint{}, fmt.Errorf("%w: snapshot outside its session", collection.ErrEquitySessionUnverified)
		}
		return pricePoint{}, errUnavailableExtendedQuote
	}
	if tradedAt.Add(time.Second).After(at) {
		return pricePoint{}, errFutureExtendedTrade
	}
	return pricePoint{price: lastDone, at: tradedAt, receivedAt: snapshot.receivedAt}, nil
}

type sessionTick struct {
	pricePoint
	session quotev1.TradeSession
}

func (t sessionTick) matches(window sessionWindow) bool {
	return window.contains(t.at) && t.matchesSession(window.session)
}

func (t sessionTick) conflicts(window sessionWindow, at time.Time) bool {
	if t.at.Add(time.Second).After(at) {
		return false
	}
	inWindow, matchesSession := window.contains(t.at), t.matchesSession(window.session)
	return inWindow && !matchesSession || matchesSession && !inWindow && window.sameTradingDay(t.at)
}

func (t sessionTick) matchesSession(session collection.EquitySession) bool {
	want, ok := map[collection.EquitySession]quotev1.TradeSession{
		collection.EquityRegular:    quotev1.TradeSession_NORMAL_TRADE,
		collection.EquityPreMarket:  quotev1.TradeSession_PRE_TRADE,
		collection.EquityPostMarket: quotev1.TradeSession_POST_TRADE,
		collection.EquityOvernight:  quotev1.TradeSession_OVERNIGHT_TRADE,
	}[session]
	return ok && t.session == want
}

// recentTrades checks the symbol in the raw response because the SDK only returns the trades.
func (c *Client) recentTrades(ctx context.Context, symbol string, count int) ([]sessionTick, error) {
	api, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}
	const path = "/quote/trades"
	request := map[string]any{"symbol": symbol, "count": count}
	var result struct {
		Symbol string
		Trades []struct {
			Timestamp, Volume, Price json.Number
			Session                  *quotev1.TradeSession `json:"trade_session"`
		}
	}
	_, err = marketRequest(ctx, path, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, api.http.Post(ctx, path, request, &result)
	})
	receivedAt := time.Now().UTC()
	if err != nil {
		return nil, fmt.Errorf("longbridge recent trades: %w", safeQuoteError(err))
	}
	if result.Symbol != symbol || result.Trades == nil || len(result.Trades) > count {
		return nil, fmt.Errorf("%w: mismatched trades response", collection.ErrEquitySessionUnverified)
	}
	trades := make([]sessionTick, 0, len(result.Trades))
	for _, trade := range result.Trades {
		timestamp, timestampErr := trade.Timestamp.Int64()
		volume, volumeErr := trade.Volume.Int64()
		price, priceErr := decimal.NewFromString(trade.Price.String())
		if timestampErr != nil || timestamp <= 0 || volumeErr != nil || volume <= 0 || priceErr != nil || !price.IsPositive() ||
			trade.Session == nil || *trade.Session < quotev1.TradeSession_NORMAL_TRADE || *trade.Session > quotev1.TradeSession_OVERNIGHT_TRADE {
			return nil, fmt.Errorf("%w: invalid trade evidence", collection.ErrEquitySessionUnverified)
		}
		trades = append(trades, sessionTick{pricePoint{price: price, at: time.Unix(timestamp, 0).UTC(), receivedAt: receivedAt}, *trade.Session})
	}
	return trades, nil
}
