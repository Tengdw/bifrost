package collection

import (
	"time"

	"github.com/shopspring/decimal"
)

// PriceBasis 保留实际报价，历史换算不需要从已换算的美元单价反推。
type PriceBasis struct {
	Market     string
	Currency   string
	Price      decimal.Decimal
	PricedAt   time.Time
	ReceivedAt time.Time
	FX         *FXBasis
	Inverse    bool
}

type FXBasis struct {
	Currency   string
	Rate       decimal.Decimal
	Source     string
	Market     string
	PricedAt   time.Time
	ReceivedAt time.Time
}

func (b PriceBasis) USDPrice() decimal.Decimal {
	if b.FX == nil {
		return b.Price
	}
	if b.Inverse {
		return b.FX.Rate.Div(b.Price)
	}
	return b.Price.Mul(b.FX.Rate)
}

func (q Quote) WithUSDBasis(market string) Quote {
	q.Basis = q.basis(market, "USD", nil, false)
	return q
}

func (q Quote) basis(market, currency string, fx *FXBasis, inverse bool) *PriceBasis {
	return &PriceBasis{
		Market: market, Currency: currency, Price: q.Price, PricedAt: q.PricedAt,
		ReceivedAt: q.ReceivedAt, FX: fx, Inverse: inverse,
	}
}

func (r stableRoute) fxBasis(currency string) *FXBasis {
	// OKX 回退只替换现货腿，仍使用币安现货的直接美元汇率。
	return &FXBasis{
		Currency: currency, Rate: r.usd.Price, Source: r.usd.Source, Market: "binance_spot",
		PricedAt: r.usd.PricedAt, ReceivedAt: r.usd.ReceivedAt,
	}
}

func latestTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
