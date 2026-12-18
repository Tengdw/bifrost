package collection

import (
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

type EquitySession string

type EquityFallback string

const (
	EquityMarketClosed EquityFallback = "market_closed"
	EquityNoTrades     EquityFallback = "session_no_trades"
)

var (
	ErrEquitySessionUnverified = errors.New("unverified equity session")
	ErrEquitySessionNoTrades   = errors.New("equity session has no trades")
)

const (
	EquityRegular    EquitySession = "regular"
	EquityPreMarket  EquitySession = "pre_market"
	EquityPostMarket EquitySession = "post_market"
	EquityOvernight  EquitySession = "overnight"
)

func (s EquitySession) IsExtended() bool {
	return s == EquityPreMarket || s == EquityPostMarket || s == EquityOvernight
}

type Quote struct {
	// SelectedAt is the eligibility cutoff used by a target-aware equity source.
	SelectedAt     time.Time        `json:"-"`
	BidPrice       *decimal.Decimal `json:"bidPrice,omitempty"`
	AskPrice       *decimal.Decimal `json:"askPrice,omitempty"`
	Price          decimal.Decimal  `json:"price"`
	Source         string           `json:"source"`
	Path           string           `json:"path"`
	PricedAt       time.Time        `json:"pricedAt"`
	EquityFallback EquityFallback   `json:"equityFallback,omitempty"`
	SourceSession  EquitySession    `json:"sourceSession,omitempty"`
	TradingDay     string           `json:"tradingDay,omitempty"`
	MarketOpen     bool             `json:"marketOpen,omitempty"`
	VerifiedClose  bool             `json:"verifiedClose,omitempty"`
	ValidBefore    time.Time        `json:"-"`
	ReceivedAt     time.Time        `json:"-"`
	Basis          *PriceBasis      `json:"-"`
}

// PriceBook 的输入在批次开始时复制；同批汇率固定，不因后续行情更新而变化。
type PriceBook struct {
	equities map[string]Quote
	usdt     stableRoute
	usdc     stableRoute
	okxUSDT  stableRoute
}

type stableRoute struct {
	market string
	quotes map[string]Quote
	usd    *Quote
}

// FreezePrices 兼容已有的美股报价和 USDT 路线调用方。
func FreezePrices(direct, usdt map[string]Quote, fx *Quote) *PriceBook {
	p := FreezeStablePrices(usdt, nil, fx, nil)
	p.equities = maps.Clone(direct)
	return p
}

// FreezeStablePrices 按基础资产冻结两组现货报价和对应的美元汇率。
func FreezeStablePrices(usdt, usdc map[string]Quote, usdtUSD, usdcUSD *Quote) *PriceBook {
	return &PriceBook{
		usdt: freezeStableRoute("binance_spot", usdt, usdtUSD),
		usdc: freezeStableRoute("binance_spot", usdc, usdcUSD),
	}
}

// WithOKXUSDT 冻结 OKX 专用现货回退，共用本批次的直接 USDT/USD 汇率。
func (p *PriceBook) WithOKXUSDT(quotes map[string]Quote) *PriceBook {
	book := *p
	book.okxUSDT = freezeStableRoute("okx_spot", quotes, p.usdt.usd)
	return &book
}

func (p *PriceBook) ResolveOKX(asset, class string, at time.Time) (Quote, bool) {
	q, ok := p.Resolve(asset, class, at)
	if ok || p == nil || class == "us_equity" {
		return q, ok
	}
	return p.okxUSDT.resolve(asset, "USDT", at)
}

func freezeStableRoute(market string, quotes map[string]Quote, usd *Quote) stableRoute {
	if usd != nil {
		quote := *usd
		usd = &quote
	}
	return stableRoute{market: market, quotes: maps.Clone(quotes), usd: usd}
}

func valid(q Quote, at time.Time) bool {
	return q.Price.IsPositive() && q.Source != "" && !q.PricedAt.IsZero() && !q.PricedAt.After(at) && at.Sub(q.PricedAt) <= 5*time.Minute
}
func (p *PriceBook) Resolve(asset, class string, at time.Time) (Quote, bool) {
	if asset == "USD" {
		return (Quote{Price: decimal.NewFromInt(1), Source: "USD", Path: "USD", PricedAt: at, ReceivedAt: at}).WithUSDBasis("usd_cash"), true
	}
	if p == nil {
		return Quote{}, false
	}
	if class == "us_equity" {
		q := p.equities["us_equity:"+asset]
		if q.ApplicableEquityPrice(at) {
			return q, true
		}
		return Quote{}, false
	}
	switch asset {
	case "USDC":
		return p.usdc.resolveStablecoin(asset, "USDT", p.usdt, at)
	case "USDT":
		return p.usdt.resolveStablecoin(asset, "USDC", p.usdc, at)
	}
	if q, ok := p.usdt.resolve(asset, "USDT", at); ok {
		return q, true
	}
	return p.usdc.resolve(asset, "USDC", at)
}

var equityLocation = sync.OnceValues(func() (*time.Location, error) {
	return time.LoadLocation("America/New_York")
})

func (q Quote) ApplicableEquityPrice(at time.Time) bool {
	if !q.Price.IsPositive() || q.Source == "" || q.PricedAt.IsZero() || q.PricedAt.After(at) {
		return false
	}
	if !q.ValidBefore.IsZero() && !at.Before(q.ValidBefore) {
		return false
	}
	if q.SourceSession.IsExtended() || q.SourceSession == EquityRegular && !q.MarketOpen &&
		(q.EquityFallback == EquityMarketClosed || q.EquityFallback == EquityNoTrades) {
		return q.TradingDay != "" && !q.ValidBefore.IsZero()
	}
	if q.VerifiedClose && q.TradingDay != "" {
		if !q.ValidBefore.IsZero() {
			return true
		}
		// 旧收盘记录没有交易日历给出的截止，按下一次可能开盘保守截断。
		loc, err := equityLocation()
		if err != nil {
			return false
		}
		day := q.PricedAt.In(loc).AddDate(0, 0, 1)
		for day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			day = day.AddDate(0, 0, 1)
		}
		open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, loc)
		return at.Before(open)
	}
	if !q.MarketOpen || !valid(q, at) {
		return false
	}
	if !q.ValidBefore.IsZero() {
		return true
	}
	// 无已核验收盘时刻的盘中旧报价，跨过可能的半日收盘或常规收盘即失效。
	loc, err := equityLocation()
	if err != nil {
		return false
	}
	market := q.PricedAt.In(loc)
	closeHour := 16
	if market.Hour() < 13 {
		closeHour = 13
	}
	close := time.Date(market.Year(), market.Month(), market.Day(), closeHour, 0, 0, 0, loc)
	return at.Before(close)
}

// HasSpotPrice distinguishes a missing USD conversion from a missing market quote.
func (p *PriceBook) HasSpotPrice(asset string, at time.Time, okxOnly bool) bool {
	if p == nil {
		return false
	}
	if okxOnly {
		return valid(p.okxUSDT.quotes[asset], at)
	}
	if valid(p.usdt.quotes[asset], at) || valid(p.usdc.quotes[asset], at) {
		return true
	}
	return (asset == "USDT" && valid(p.usdt.quotes["USDC"], at)) ||
		(asset == "USDC" && valid(p.usdc.quotes["USDT"], at))
}

func (r stableRoute) resolveStablecoin(asset, other string, fallback stableRoute, at time.Time) (Quote, bool) {
	if q, ok := r.resolve(asset, asset, at); ok {
		return q, true
	}
	if q, ok := fallback.resolve(asset, other, at); ok {
		return q, true
	}
	// 只有反向交叉盘时，用另一稳定币的美元汇率除以该报价。
	cross, ok := r.quotes[other]
	if !ok || !valid(cross, at) || fallback.usd == nil || !valid(*fallback.usd, at) {
		return Quote{}, false
	}
	pricedAt := cross.PricedAt
	if fallback.usd.PricedAt.Before(pricedAt) {
		pricedAt = fallback.usd.PricedAt
	}
	return Quote{
		Price:      fallback.usd.Price.Div(cross.Price),
		Source:     fallback.usd.Source + " ÷ " + cross.Source,
		Path:       other + "/USD ÷ " + other + "/" + asset,
		PricedAt:   pricedAt,
		ReceivedAt: latestTime(cross.ReceivedAt, fallback.usd.ReceivedAt),
		Basis:      cross.basis(r.market, asset, fallback.fxBasis(other), true),
	}, true
}

func (r stableRoute) resolve(asset, stablecoin string, at time.Time) (Quote, bool) {
	if r.usd == nil || !valid(*r.usd, at) {
		return Quote{}, false
	}
	if asset == stablecoin {
		return r.usd.WithUSDBasis(r.market), true
	}
	q, ok := r.quotes[asset]
	if !ok || !valid(q, at) {
		return Quote{}, false
	}
	q.Basis = q.basis(r.market, stablecoin, r.fxBasis(stablecoin), false)
	q.Price = q.Price.Mul(r.usd.Price)
	q.ReceivedAt = latestTime(q.ReceivedAt, r.usd.ReceivedAt)
	q.Source += " × " + r.usd.Source
	q.Path = asset + "/" + stablecoin + " × " + stablecoin + "/USD"
	if r.usd.PricedAt.Before(q.PricedAt) {
		q.PricedAt = r.usd.PricedAt
	}
	return q, true
}
func EquityMidpoint(bid, ask decimal.Decimal, at time.Time, source string) (Quote, bool) {
	if !bid.IsPositive() || !ask.IsPositive() || bid.GreaterThan(ask) {
		return Quote{}, false
	}
	return Quote{BidPrice: &bid, AskPrice: &ask, Price: bid.Add(ask).Div(decimal.NewFromInt(2)), Source: source, Path: "USD bid/ask midpoint", PricedAt: at}, true
}
