package longbridge

import (
	"context"
	"log/slog"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/collection"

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
	Intraday(ctx context.Context, symbol string) ([]pricePoint, error)
	LatestPrice(ctx context.Context, symbol string) (pricePoint, error)
}

type Provider struct {
	client     MarketData
	newYork    *time.Location
	days       providerCache[string, sessions]
	closes     providerCache[securityDay, collection.Quote]
	currencies providerCache[securityDay, string]
	intraday   providerCache[snapshotKey, collection.Quote]
}

type sessions struct {
	open, close, previousClose time.Time
}

type securityDay struct {
	symbol, day string
}

type snapshotKey struct {
	symbol string
	at     time.Time
}

func NewProvider(client MarketData) *Provider {
	newYork, _ := newYorkLocation()
	return &Provider{
		client:     client,
		newYork:    newYork,
		days:       newProviderCache[string, sessions](32),
		closes:     newProviderCache[securityDay, collection.Quote](1024),
		currencies: newProviderCache[securityDay, string](1024),
		intraday:   newProviderCache[snapshotKey, collection.Quote](1024),
	}
}

// Quote 按快照时点返回常规盘中行情或最近已核验收盘价。
// symbol 是已与币安目录核验的交易代码，例如 MU。
func (p *Provider) Quote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool) {
	return p.quote(ctx, symbol, at, true)
}

// CloseQuote 在常规时段以外返回截至 at 最近一个交易日的已核验收盘价。
func (p *Provider) CloseQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool) {
	return p.quote(ctx, symbol, at, false)
}

func (p *Provider) quote(ctx context.Context, symbol string, at time.Time, allowIntraday bool) (collection.Quote, bool) {
	if p == nil || p.client == nil || p.newYork == nil || symbol == "" || at.IsZero() {
		return collection.Quote{}, false
	}
	at = at.In(p.newYork)
	today := midnight(at)
	day, ok := p.days.get(ctx, today.Format(time.DateOnly), func() (sessions, bool) {
		return p.tradingSessions(ctx, today)
	})
	if !ok {
		return collection.Quote{}, false
	}
	closedAt := day.previousClose
	if !day.open.IsZero() && !at.Before(day.open) {
		if at.Before(day.close) {
			client, ok := p.client.(intradayMarketData)
			if !allowIntraday || !ok {
				return collection.Quote{}, false
			}
			key := snapshotKey{symbol: symbol, at: at.UTC()}
			return p.intraday.get(ctx, key, func() (collection.Quote, bool) {
				return p.intradayQuote(ctx, client, symbol, day.open, at)
			})
		}
		closedAt = day.close
	}
	return p.closeQuote(ctx, symbol, closedAt)
}

func (p *Provider) closeQuote(ctx context.Context, symbol string, closedAt time.Time) (collection.Quote, bool) {
	if closedAt.IsZero() {
		return collection.Quote{}, false
	}

	key := securityDay{symbol: symbol + ".US", day: closedAt.Format(time.DateOnly)}
	return p.closes.get(ctx, key, func() (collection.Quote, bool) {
		price, err := p.client.DailyClose(ctx, key.symbol, midnight(closedAt))
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "daily_close", "reason", applog.FailureReason(err))
			return collection.Quote{}, false
		}
		if !price.IsPositive() {
			return collection.Quote{}, false
		}
		return collection.Quote{
			Price:         price,
			Source:        "longbridge-daily-close",
			Path:          symbol + "/USD",
			PricedAt:      closedAt,
			ReceivedAt:    time.Now().UTC(),
			TradingDay:    key.day,
			VerifiedClose: true,
		}, true
	})
}

func (p *Provider) intradayQuote(ctx context.Context, client intradayMarketData, symbol string, openedAt, at time.Time) (collection.Quote, bool) {
	key := securityDay{symbol: symbol + ".US", day: openedAt.Format(time.DateOnly)}
	currency, ok := p.currencies.get(ctx, key, func() (string, bool) {
		currency, err := client.Currency(ctx, key.symbol)
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "static_info", "reason", applog.FailureReason(err))
			return "", false
		}
		return currency, currency != ""
	})
	if !ok || currency != "USD" {
		return collection.Quote{}, false
	}

	source := "longbridge-intraday-minute-close"
	var best pricePoint
	lines, err := client.Intraday(ctx, key.symbol)
	receivedAt := time.Now().UTC()
	if err != nil {
		slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "intraday", "reason", applog.FailureReason(err))
		lines = nil
	}
	for _, line := range lines {
		// 分时记录标的是分钟起点。只有完整结束的分钟才可使用其收盘价。
		end := line.at.Add(time.Minute)
		if !line.at.Before(openedAt) && validIntradayPrice(line.price, end, openedAt, at) && end.After(best.at) {
			best = pricePoint{price: line.price, at: end}
		}
	}
	if best.at.IsZero() {
		source = "longbridge-regular-quote"
		best, err = client.LatestPrice(ctx, key.symbol)
		receivedAt = time.Now().UTC()
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "quote", "reason", applog.FailureReason(err))
			return collection.Quote{}, false
		}
		// 报价只精确到秒，同秒内无法确认成交先于快照。
		if best.at.Add(time.Second).After(at) || !validIntradayPrice(best.price, best.at, openedAt, at) {
			return collection.Quote{}, false
		}
	}
	return collection.Quote{
		Price:      best.price,
		Source:     source,
		Path:       symbol + "/USD",
		PricedAt:   best.at,
		ReceivedAt: receivedAt,
		TradingDay: key.day,
		MarketOpen: true,
	}, true
}

func validIntradayPrice(price decimal.Decimal, pricedAt, openedAt, snapshotAt time.Time) bool {
	return price.IsPositive() && !pricedAt.Before(openedAt) && !pricedAt.After(snapshotAt) &&
		snapshotAt.Sub(pricedAt) <= 5*time.Minute
}

func (p *Provider) tradingSessions(ctx context.Context, today time.Time) (sessions, bool) {
	// 长桥限制单次日历查询不超过一个月。
	start := today.AddDate(0, 0, -27)
	days, err := p.client.TradingDays(ctx, start, today)
	if err != nil {
		slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "trading_days", "reason", applog.FailureReason(err))
		return sessions{}, false
	}
	var day sessions
	if half, ok := days[today.Format(time.DateOnly)]; ok {
		day.open = time.Date(today.Year(), today.Month(), today.Day(), 9, 30, 0, 0, today.Location())
		day.close = regularClose(today, half)
	}
	for prior := today.AddDate(0, 0, -1); !prior.Before(start); prior = prior.AddDate(0, 0, -1) {
		if half, ok := days[prior.Format(time.DateOnly)]; ok {
			day.previousClose = regularClose(prior, half)
			break
		}
	}
	return day, !day.close.IsZero() || !day.previousClose.IsZero()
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
