package collection

import (
	"maps"
	"time"

	"github.com/shopspring/decimal"
)

type Quote struct {
	BidPrice      *decimal.Decimal `json:"bidPrice,omitempty"`
	AskPrice      *decimal.Decimal `json:"askPrice,omitempty"`
	Price         decimal.Decimal  `json:"price"`
	Source        string           `json:"source"`
	Path          string           `json:"path"`
	PricedAt      time.Time        `json:"pricedAt"`
	TradingDay    string           `json:"tradingDay,omitempty"`
	MarketOpen    bool             `json:"marketOpen,omitempty"`
	VerifiedClose bool             `json:"verifiedClose,omitempty"`
}

// PriceBook 的输入在批次开始时复制；同批汇率固定，不因后续行情更新而变化。
type PriceBook struct {
	equities map[string]Quote
	usdt     stableRoute
	usdc     stableRoute
	okxUSDT  stableRoute
}

type stableRoute struct {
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
		usdt: freezeStableRoute(usdt, usdtUSD),
		usdc: freezeStableRoute(usdc, usdcUSD),
	}
}

// WithOKXUSDT 冻结 OKX 专用现货回退，共用本批次的直接 USDT/USD 汇率。
func (p *PriceBook) WithOKXUSDT(quotes map[string]Quote) *PriceBook {
	book := *p
	book.okxUSDT = freezeStableRoute(quotes, p.usdt.usd)
	return &book
}

func (p *PriceBook) ResolveOKX(asset, class string, at time.Time) (Quote, bool) {
	q, ok := p.Resolve(asset, class, at)
	if ok || p == nil || class == "us_equity" {
		return q, ok
	}
	return p.okxUSDT.resolve(asset, "USDT", at)
}

func freezeStableRoute(quotes map[string]Quote, usd *Quote) stableRoute {
	if usd != nil {
		quote := *usd
		usd = &quote
	}
	return stableRoute{quotes: maps.Clone(quotes), usd: usd}
}

func valid(q Quote, at time.Time) bool {
	return q.Price.IsPositive() && q.Source != "" && !q.PricedAt.IsZero() && !q.PricedAt.After(at) && at.Sub(q.PricedAt) <= 5*time.Minute
}
func (p *PriceBook) Resolve(asset, class string, at time.Time) (Quote, bool) {
	if asset == "USD" {
		return Quote{Price: decimal.NewFromInt(1), Source: "USD", Path: "USD", PricedAt: at}, true
	}
	if p == nil {
		return Quote{}, false
	}
	if class == "us_equity" {
		q, ok := p.equities["us_equity:"+asset]
		if !ok {
			return Quote{}, false
		}
		if q.VerifiedClose && q.TradingDay != "" && !q.PricedAt.After(at) && q.Price.IsPositive() {
			return q, true
		}
		if q.MarketOpen && valid(q, at) {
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
		Price:    fallback.usd.Price.Div(cross.Price),
		Source:   fallback.usd.Source + " ÷ " + cross.Source,
		Path:     other + "/USD ÷ " + other + "/" + asset,
		PricedAt: pricedAt,
	}, true
}

func (r stableRoute) resolve(asset, stablecoin string, at time.Time) (Quote, bool) {
	if r.usd == nil || !valid(*r.usd, at) {
		return Quote{}, false
	}
	if asset == stablecoin {
		return *r.usd, true
	}
	q, ok := r.quotes[asset]
	if !ok || !valid(q, at) {
		return Quote{}, false
	}
	q.Price = q.Price.Mul(r.usd.Price)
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
