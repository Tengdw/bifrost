package longbridge

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"

	"github.com/shopspring/decimal"
)

// MarketData 提供美股交易日历和不复权的常规时段日线收盘价。
type MarketData interface {
	// TradingDays 按纽约自然日查询闭区间。只有交易日出现在结果中，值表示是否半日市。
	TradingDays(ctx context.Context, start, end time.Time) (map[string]bool, error)
	// DailyClose 查询带 .US 后缀的标的在指定纽约自然日的收盘价。
	DailyClose(ctx context.Context, symbol string, day time.Time) (decimal.Decimal, error)
}

type intradayMarketData interface {
	Currency(ctx context.Context, symbol string) (string, error)
	intraday(ctx context.Context, symbol string, openedAt, at time.Time) ([]pricePoint, error)
	LatestPrice(ctx context.Context, symbol string) (pricePoint, error)
}

type Provider struct {
	client              MarketData
	newYork             *time.Location
	days                providerCache[string, sessions]
	closes              providerCache[securityDay, collection.Quote]
	currencies          providerCache[securityDay, string]
	intraday            providerCache[snapshotKey, collection.Quote]
	targets             providerCache[snapshotKey, collection.Quote]
	extendedEffectiveAt time.Time
}

type sessions struct {
	open, close, previousClose, nextOpen time.Time
	calendar                             map[string]bool
}

type securityDay struct {
	symbol, day string
}

type snapshotKey struct {
	symbol string
	at     time.Time
}

func NewProvider(client MarketData) *Provider {
	return NewProviderWithExtendedTrades(client, time.Time{})
}

// NewProviderWithExtendedTrades enables extended trading quotes at a fixed target time.
func NewProviderWithExtendedTrades(client MarketData, effectiveAt time.Time) *Provider {
	newYork, _ := newYorkLocation()
	return &Provider{
		client:              client,
		newYork:             newYork,
		days:                newProviderCache[string, sessions](32),
		closes:              newProviderCache[securityDay, collection.Quote](1024),
		currencies:          newProviderCache[securityDay, string](1024),
		intraday:            newProviderCache[snapshotKey, collection.Quote](1024),
		targets:             newProviderCache[snapshotKey, collection.Quote](1024),
		extendedEffectiveAt: effectiveAt,
	}
}

// Quote 按快照时点返回常规盘中行情或最近已核验收盘价。
// symbol 是已与币安目录核验的交易代码，例如 MU。
func (p *Provider) Quote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool) {
	q, ok, _ := p.LiveQuote(ctx, symbol, at)
	return q, ok
}

// LiveQuote reports unsuccessful market-data requests separately from missing prices.
func (p *Provider) LiveQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool, error) {
	return p.LiveQuoteAt(ctx, symbol, at, at)
}

// LiveQuoteAt selects the policy by the scheduled target. The legacy policy
// continues to use the actual collection time for independent snapshots.
func (p *Provider) LiveQuoteAt(ctx context.Context, symbol string, target, asOf time.Time) (collection.Quote, bool, error) {
	if p.ExtendedTradesAt(target) {
		key := snapshotKey{symbol: symbol, at: target.UTC()}
		return p.targets.get(ctx, key, func() (collection.Quote, bool, error) {
			return p.targetQuote(ctx, symbol, target)
		})
	}
	return p.quote(ctx, symbol, asOf, true)
}

// targetQuote applies one cutoff and one evidence policy to live collection and backfill.
func (p *Provider) targetQuote(ctx context.Context, symbol string, target time.Time) (collection.Quote, bool, error) {
	if p.client == nil || p.newYork == nil || symbol == "" || target.IsZero() {
		return collection.Quote{}, false, nil
	}
	parent := ctx
	ctx, cancel := targetRequestBudget(ctx)
	defer cancel()
	at := target.In(p.newYork)
	day, ok, err := p.sessionsAt(ctx, at)
	if !ok {
		if err == nil {
			err = collection.ErrEquitySessionUnverified
		}
		return collection.Quote{}, false, err
	}

	var q collection.Quote
	switch window := day.extendedWindow(at); {
	case window.session.IsExtended():
		q, ok, err = p.extendedQuote(ctx, symbol, day, window, at)
	case day.regularAt(at):
		client, supportsIntraday := p.client.(intradayMarketData)
		if !supportsIntraday {
			return collection.Quote{}, false, nil
		}
		q, ok, err = p.intradayQuote(ctx, client, symbol, day, at, true)
		if ok {
			q.SourceSession = collection.EquityRegular
		}
	default:
		closedAt := day.lastClose(at)
		q, ok, err = p.closedMarketQuote(ctx, symbol, day, closedAt, at)
	}
	if expired := parent.Err(); expired != nil {
		return collection.Quote{}, false, expired
	}
	if ok {
		q.SelectedAt = target
	} else {
		err = holdingrequest.MergeSourceFailures(err)
	}
	return q, ok, err
}

// ExtendedTradesAt reports whether the target uses the extended-hours policy.
func (p *Provider) ExtendedTradesAt(target time.Time) bool {
	return p != nil && !p.extendedEffectiveAt.IsZero() && !target.Before(p.extendedEffectiveAt)
}

// CloseQuote 在常规时段以外返回截至 at 最近一个交易日的已核验收盘价。
func (p *Provider) CloseQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool) {
	q, ok, _ := p.quote(ctx, symbol, at, false)
	return q, ok
}

func (p *Provider) quote(ctx context.Context, symbol string, at time.Time, allowIntraday bool) (collection.Quote, bool, error) {
	if p == nil || p.client == nil || p.newYork == nil || symbol == "" || at.IsZero() {
		return collection.Quote{}, false, nil
	}
	at = at.In(p.newYork)
	day, ok, err := p.sessionsAt(ctx, at)
	if !ok {
		return collection.Quote{}, false, err
	}
	if day.regularAt(at) {
		client, ok := p.client.(intradayMarketData)
		if !allowIntraday || !ok {
			return collection.Quote{}, false, nil
		}
		key := snapshotKey{symbol: symbol, at: at.UTC()}
		return p.intraday.get(ctx, key, func() (collection.Quote, bool, error) {
			return p.intradayQuote(ctx, client, symbol, day, at, false)
		})
	}
	q, ok, err := p.closeQuote(ctx, symbol, day.lastClose(at))
	if ok {
		q.ValidBefore = day.closeValidBefore(at)
	}
	return q, ok, err
}

func (p *Provider) sessionsAt(ctx context.Context, at time.Time) (sessions, bool, error) {
	today := midnight(at)
	return p.days.get(ctx, today.Format(time.DateOnly), func() (sessions, bool, error) {
		return p.tradingSessions(ctx, today)
	})
}

func (s sessions) regularAt(at time.Time) bool {
	return !s.open.IsZero() && !at.Before(s.open) && at.Before(s.close)
}

func (p *Provider) closeQuote(ctx context.Context, symbol string, closedAt time.Time) (collection.Quote, bool, error) {
	if closedAt.IsZero() {
		return collection.Quote{}, false, nil
	}

	key := securityDay{symbol: symbol + ".US", day: closedAt.Format(time.DateOnly)}
	return p.closes.get(ctx, key, func() (collection.Quote, bool, error) {
		price, err := p.client.DailyClose(ctx, key.symbol, midnight(closedAt))
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "daily_close", "reason", applog.FailureReason(err))
			return collection.Quote{}, false, err
		}
		if !price.IsPositive() {
			return collection.Quote{}, false, nil
		}
		return collection.Quote{
			Price:         price,
			Source:        "longbridge-daily-close",
			Path:          symbol + "/USD",
			PricedAt:      closedAt,
			ReceivedAt:    time.Now().UTC(),
			TradingDay:    key.day,
			VerifiedClose: true,
		}, true, nil
	})
}

func (p *Provider) intradayQuote(ctx context.Context, client intradayMarketData, symbol string, day sessions, at time.Time, targetAware bool) (collection.Quote, bool, error) {
	openedAt := day.open
	history, supportsHistory := p.client.(historicalMarketData)
	checkMinute := targetAware && supportsHistory && !at.Before(openedAt.Add(time.Minute))
	sources := 2 // 分时和快照
	if targetAware {
		sources++ // 常规快照不足时仍可查逐笔
	}
	if checkMinute {
		sources++
	}
	planMarketSources(ctx, sources+1, false) // 含币种核对
	key := securityDay{symbol: symbol + ".US", day: openedAt.Format(time.DateOnly)}
	currency, ok, err := p.currencies.get(ctx, key, func() (string, bool, error) {
		currency, err := client.Currency(ctx, key.symbol)
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "static_info", "reason", applog.FailureReason(err))
			return "", false, err
		}
		return currency, currency != "", nil
	})
	if !ok || currency != "USD" {
		return collection.Quote{}, false, err
	}

	window := sessionWindow{collection.EquityRegular, day.open, day.close, midnight(at)}
	planMarketSources(ctx, sources, checkMinute)
	source := "longbridge-intraday-minute-close"
	var best pricePoint
	var lines []pricePoint
	var receivedAt time.Time
	readIntraday := func(ctx context.Context) error {
		var err error
		lines, err = client.intraday(ctx, key.symbol, openedAt, at)
		receivedAt = time.Now().UTC()
		return err
	}
	var minute collection.Quote
	var minuteFound bool
	readHistory := func(ctx context.Context) error {
		var err error
		minute, minuteFound, err = historicalMinuteQuote(ctx, history, symbol, window, at, day.close)
		return err
	}
	var intradayErr, historyErr error
	var concurrent bool
	if _, httpClient := p.client.(*Client); checkMinute && httpClient {
		intradayErr, historyErr, concurrent = parallelMinutes(ctx, readIntraday, readHistory)
	}
	if !concurrent {
		if checkMinute {
			intradayErr = readIntraday(ctx)
			historyErr = readHistory(ctx)
		} else {
			intradayErr = readIntraday(ctx)
		}
	}
	if intradayErr != nil {
		slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "intraday", "reason", applog.FailureReason(intradayErr))
		lines = nil
	}
	for _, line := range lines {
		// 分时记录标的是分钟起点。只有完整结束的分钟才可使用其收盘价。
		end := line.at.Add(time.Minute)
		if !line.at.Before(openedAt) && validIntradayPrice(line.price, end, openedAt, at) && end.After(best.at) {
			best = pricePoint{price: line.price, at: end}
		}
	}
	// 两种分钟证据均截至目标。结束时刻相同时，优先采用可按交易日复核的历史分钟。
	if minuteFound && !minute.PricedAt.Before(best.at) {
		return minute, true, nil
	}
	intradayErr = errors.Join(intradayErr, historyErr)
	if best.at.IsZero() {
		fallbackSources := 1
		if targetAware {
			fallbackSources++
		}
		planMarketSources(ctx, fallbackSources, false)
		source = "longbridge-regular-quote"
		best, err = client.LatestPrice(ctx, key.symbol)
		receivedAt = time.Now().UTC()
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "quote", "reason", applog.FailureReason(err))
		}
		// 报价只精确到秒，同秒内无法确认成交先于快照。
		intradayErr = errors.Join(intradayErr, err)
		if err != nil || best.at.Add(time.Second).After(at) || !validIntradayPrice(best.price, best.at, openedAt, at) {
			best = pricePoint{}
		}
		// 只有缺少合格分钟时才比较常规快照和逐笔，选择最近且已结束的一秒。
		if targetAware && best.at.Before(at.Truncate(time.Second).Add(-time.Second)) {
			trades, tradesErr := p.sessionTrades(ctx, symbol, at)
			tick, evidenceErr := latestSessionTick(trades, window)
			intradayErr = errors.Join(intradayErr, tradesErr, evidenceErr)
			if tick.at.After(best.at) && validIntradayPrice(tick.price, tick.at, openedAt, at) {
				best, source, receivedAt = tick, "longbridge-regular-trade", tick.receivedAt
			}
		}
		if best.at.IsZero() {
			return collection.Quote{}, false, intradayErr
		}
	}
	return collection.Quote{
		Price:       best.price,
		Source:      source,
		Path:        symbol + "/USD",
		PricedAt:    best.at,
		ReceivedAt:  receivedAt,
		TradingDay:  key.day,
		MarketOpen:  true,
		ValidBefore: day.close,
	}, true, nil
}

func validIntradayPrice(price decimal.Decimal, pricedAt, openedAt, snapshotAt time.Time) bool {
	return price.IsPositive() && !pricedAt.Before(openedAt) && !pricedAt.After(snapshotAt) &&
		snapshotAt.Sub(pricedAt) <= 5*time.Minute
}

func (p *Provider) tradingSessions(ctx context.Context, today time.Time) (sessions, bool, error) {
	// 长桥限制单次日历查询不超过一个月。
	start, end := today.AddDate(0, 0, -20), today.AddDate(0, 0, 7)
	days, err := p.client.TradingDays(ctx, start, end)
	if err != nil {
		slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "trading_days", "reason", applog.FailureReason(err))
		return sessions{}, false, err
	}
	day := sessionsOn(days, today)
	day.calendar = days
	for prior := today.AddDate(0, 0, -1); !prior.Before(start); prior = prior.AddDate(0, 0, -1) {
		if half, ok := days[prior.Format(time.DateOnly)]; ok {
			day.previousClose = regularClose(prior, half)
			break
		}
	}
	for next := today.AddDate(0, 0, 1); !next.After(end); next = next.AddDate(0, 0, 1) {
		if _, ok := days[next.Format(time.DateOnly)]; ok {
			day.nextOpen = regularOpen(next)
			break
		}
	}
	return day, !day.close.IsZero() || !day.previousClose.IsZero(), nil
}

// sessionsOn uses the actual trading date and the next calendar date,
// including the next date's opening for overnight session recognition.
func sessionsOn(calendar map[string]bool, day time.Time) sessions {
	var result sessions
	if half, ok := calendar[day.Format(time.DateOnly)]; ok {
		result.open = regularOpen(day)
		result.close = regularClose(day, half)
	}
	tomorrow := day.AddDate(0, 0, 1)
	if _, ok := calendar[tomorrow.Format(time.DateOnly)]; ok {
		result.nextOpen = regularOpen(tomorrow)
	}
	return result
}

func (s sessions) lastClose(at time.Time) time.Time {
	if !s.close.IsZero() && !at.Before(s.close) {
		return s.close
	}
	return s.previousClose
}

func (s sessions) closeValidBefore(at time.Time) time.Time {
	if !s.open.IsZero() && at.Before(s.open) {
		return s.open
	}
	if !s.nextOpen.IsZero() {
		return s.nextOpen
	}
	// 日历未覆盖下一次开盘时，只沿用至最早可能的常规开盘。
	next := midnight(at).AddDate(0, 0, 1)
	for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
		next = next.AddDate(0, 0, 1)
	}
	return regularOpen(next)
}

func regularOpen(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, day.Location())
}

func midnight(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
}

func regularClose(day time.Time, half bool) time.Time {
	hour := 16
	if half {
		hour = 13
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
}
