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

type Provider struct {
	client  MarketData
	newYork *time.Location
	days    providerCache[string, sessions]
	closes  providerCache[closeKey, decimal.Decimal]
}

type sessions struct {
	open, close, previousClose time.Time
}

type closeKey struct {
	symbol, day string
}

func NewProvider(client MarketData) *Provider {
	newYork, _ := newYorkLocation()
	return &Provider{
		client:  client,
		newYork: newYork,
		days:    newProviderCache[string, sessions](32),
		closes:  newProviderCache[closeKey, decimal.Decimal](1024),
	}
}

// CloseQuote 在常规时段以外返回截至 at 最近一个交易日的已核验收盘价。
// symbol 是已与币安目录核验的交易代码，例如 MU。
func (p *Provider) CloseQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool) {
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
			return collection.Quote{}, false
		}
		closedAt = day.close
	}
	if closedAt.IsZero() {
		return collection.Quote{}, false
	}

	key := closeKey{symbol: symbol + ".US", day: closedAt.Format(time.DateOnly)}
	price, ok := p.closes.get(ctx, key, func() (decimal.Decimal, bool) {
		price, err := p.client.DailyClose(ctx, key.symbol, midnight(closedAt))
		if err != nil {
			slog.WarnContext(ctx, "Longbridge market data request failed", "operation", "daily_close", "reason", applog.FailureReason(err))
			return decimal.Decimal{}, false
		}
		return price, price.IsPositive()
	})
	if !ok {
		return collection.Quote{}, false
	}
	return collection.Quote{
		Price:         price,
		Source:        "longbridge-daily-close",
		Path:          symbol + "/USD",
		PricedAt:      closedAt,
		TradingDay:    key.day,
		VerifiedClose: true,
	}, true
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
