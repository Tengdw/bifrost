package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/okx"
	"bifrost/internal/priceobservations"

	"github.com/shopspring/decimal"
)

const binanceKlinesPath = "/api/v3/klines"

type HistoricalEquitySource interface {
	HistoricalQuote(context.Context, string, time.Time) (collection.Quote, bool, error)
}

type HistoricalPrices struct {
	client *http.Client
	equity HistoricalEquitySource

	mu   sync.Mutex
	fxAt time.Time
	fx   map[string]*collection.Quote
}

func NewHistoricalPrices(client *http.Client, equity HistoricalEquitySource) *HistoricalPrices {
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HistoricalPrices{client: &public, equity: equity}
}

// ExtendedTradesAt exposes the same target policy to the daily gap scan.
func (p *HistoricalPrices) ExtendedTradesAt(target time.Time) bool {
	source, ok := p.equity.(interface{ ExtendedTradesAt(time.Time) bool })
	return ok && source.ExtendedTradesAt(target)
}

// ClosingPrices retrieves market evidence at the historical target and reuses
// the live USD conversion rules.
func (p *HistoricalPrices) ClosingPrices(ctx context.Context, r priceobservations.Request) ([]priceobservations.Observation, error) {
	at := r.TargetAt.UTC()
	if r.Instrument == "" || r.Asset == "" || r.TargetAt.IsZero() ||
		at.Hour() != 15 || at.Minute() != 45 || at.Second() != 0 || at.Nanosecond() != 0 ||
		(r.Provider != "binance" && r.Provider != "okx") {
		return nil, errors.New("invalid historical price request")
	}
	shared := priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: r.Instrument, Scope: priceobservations.Shared},
		TargetAt: at, Origin: priceobservations.Backfill,
	}
	if r.OKXFallbackOnly {
		if r.Provider != "okx" || r.Class == "us_equity" || r.Asset == "USD" || r.Asset == "USDT" {
			return nil, errors.New("invalid historical OKX fallback request")
		}
		fx := p.cachedFX("USDT", at)
		if fx == nil {
			return nil, nil
		}
		fallback, err := p.closingOKX(ctx, r, shared, fx, nil)
		return []priceobservations.Observation{fallback}, err
	}
	if r.Class == "us_equity" {
		shared.Reason = priceobservations.MissingEquity
		if p.equity == nil {
			return []priceobservations.Observation{shared}, nil
		}
		q, ok, err := p.equity.HistoricalQuote(ctx, r.Asset, at)
		if ok && q.ApplicableEquityPrice(at) {
			q = q.WithUSDBasis("us_equity")
			shared.Quote, shared.Reason = &q, ""
		}
		return []priceobservations.Observation{shared}, err
	}
	if r.Asset == "USD" {
		shared.Reason = priceobservations.MissingQuote
		return []priceobservations.Observation{shared}, nil
	}
	return p.closingSpot(ctx, r, shared)
}

func (p *HistoricalPrices) closingSpot(ctx context.Context, r priceobservations.Request, shared priceobservations.Observation) ([]priceobservations.Observation, error) {
	at := shared.TargetAt
	usdt, usdc := map[string]collection.Quote{}, map[string]collection.Quote{}
	var marketErr error
	read := func(base, quote string, legs map[string]collection.Quote) {
		q, err := p.binanceClose(ctx, base, quote, at)
		marketErr = errors.Join(marketErr, err)
		if q != nil {
			legs[base] = *q
		}
	}
	currency := "USDT"
	if r.Asset == "USDC" {
		currency = "USDC"
	}
	firstFX, err := p.binanceFX(ctx, currency, at)
	marketErr = errors.Join(marketErr, err)
	var usdtUSD, usdcUSD *collection.Quote
	var usdtFXErr error
	if currency == "USDT" {
		usdtUSD, usdtFXErr = firstFX, err
		if r.Asset != "USDT" {
			read(r.Asset, "USDT", usdt)
		}
	} else {
		usdcUSD = firstFX
	}
	resolve := func() bool {
		book := collection.FreezeStablePrices(usdt, usdc, usdtUSD, usdcUSD)
		if q, ok := book.Resolve(r.Asset, r.Class, at); ok {
			shared.Quote, shared.Reason = &q, ""
			return true
		}
		shared.Reason = priceobservations.MissingQuote
		if book.HasSpotPrice(r.Asset, at, false) || r.Asset == "USDT" || r.Asset == "USDC" {
			shared.Reason = priceobservations.MissingFX
		}
		return false
	}
	if resolve() {
		return []priceobservations.Observation{shared}, nil
	}

	if currency == "USDT" {
		usdcUSD, err = p.binanceFX(ctx, "USDC", at)
		read(r.Asset, "USDC", usdc)
		if r.Asset == "USDT" && len(usdc) == 0 {
			read("USDC", "USDT", usdt)
		}
	} else {
		usdtUSD, err = p.binanceFX(ctx, "USDT", at)
		usdtFXErr = err
		read(r.Asset, "USDT", usdt)
		if len(usdt) == 0 {
			read("USDT", "USDC", usdc)
		}
	}
	marketErr = errors.Join(marketErr, err)
	if resolve() || r.Provider != "okx" || r.Asset == "USDT" {
		if shared.Quote != nil {
			marketErr = nil
		}
		return []priceobservations.Observation{shared}, marketErr
	}
	fallback, fallbackErr := p.closingOKX(ctx, r, shared, usdtUSD, usdtFXErr)
	return []priceobservations.Observation{shared, fallback}, closingErrors(marketErr, fallbackErr)
}

func (p *HistoricalPrices) closingOKX(ctx context.Context, r priceobservations.Request,
	fallback priceobservations.Observation, usdtUSD *collection.Quote, fxErr error) (priceobservations.Observation, error) {
	fallback.Scope, fallback.Reason = priceobservations.OKXFallback, priceobservations.MissingFX
	if usdtUSD == nil {
		return fallback, fxErr
	}
	at := fallback.TargetAt
	q, err := okx.HistoricalUSDTClose(ctx, p.client, r.Asset, at)
	fallback.Reason = priceobservations.MissingQuote
	if q != nil {
		book := collection.FreezeStablePrices(nil, nil, usdtUSD, nil).WithOKXUSDT(map[string]collection.Quote{r.Asset: *q})
		if converted, ok := book.ResolveOKX(r.Asset, r.Class, at); ok {
			fallback.Quote, fallback.Reason = &converted, ""
		}
	}
	return fallback, err
}

func closingErrors(shared, fallback error) error {
	if shared == nil && fallback == nil {
		return nil
	}
	return &priceobservations.ClosingErrors{Shared: shared, OKXFallback: fallback}
}

func (p *HistoricalPrices) cachedFX(currency string, at time.Time) *collection.Quote {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at.Equal(p.fxAt) {
		return p.fx[currency]
	}
	return nil
}

func (p *HistoricalPrices) binanceFX(ctx context.Context, currency string, at time.Time) (*collection.Quote, error) {
	if quote := p.cachedFX(currency, at); quote != nil {
		return quote, nil
	}
	q, err := p.binanceClose(ctx, currency, "USD", at)
	if err == nil && q != nil {
		p.mu.Lock()
		if !at.Equal(p.fxAt) {
			p.fxAt, p.fx = at, make(map[string]*collection.Quote)
		}
		p.fx[currency] = q
		p.mu.Unlock()
	}
	return q, err
}

func (p *HistoricalPrices) binanceClose(ctx context.Context, asset, currency string, at time.Time) (*collection.Quote, error) {
	if strings.ContainsFunc(asset, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') }) {
		return nil, nil
	}
	begin, end := at.Add(-15*time.Minute).UnixMilli(), at.UnixMilli()-1
	params := url.Values{"symbol": {asset + currency}, "interval": {"15m"}, "limit": {"1"},
		"startTime": {strconv.FormatInt(begin, 10)}, "endTime": {strconv.FormatInt(end, 10)}}
	var rows [][]json.RawMessage
	_, err := getPublicPriceData(ctx, p.client, binanceMarket+binanceKlinesPath+"?"+params.Encode(), &rows)
	if err != nil || len(rows) != 1 || len(rows[0]) != 12 {
		return nil, err
	}
	bar := rows[0]
	var start, closeAt, trades int64
	var closePrice string
	if json.Unmarshal(bar[0], &start) != nil || start != begin ||
		json.Unmarshal(bar[6], &closeAt) != nil || closeAt != end ||
		json.Unmarshal(bar[8], &trades) != nil || trades <= 0 ||
		json.Unmarshal(bar[4], &closePrice) != nil {
		return nil, nil
	}
	price, err := decimal.NewFromString(closePrice)
	if err != nil || !price.IsPositive() {
		return nil, nil
	}
	return &collection.Quote{Price: price, Source: "Binance.com Spot 15m close", Path: asset + "/" + currency,
		PricedAt: time.UnixMilli(closeAt).UTC(), ReceivedAt: time.Now().UTC()}, nil
}
