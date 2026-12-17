package historymigration

import (
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
)

// legacyQuote projects only facts the old observation actually retained.
// Historical quote metadata lacks receipt times, and some paths retain only
// the combined USD unit price and the earliest observation time of both legs.
func legacyQuote(ref BatchRef, run *legacyRun, item legacyItem, observed *time.Time) *priceobservations.Observation {
	if item.Quote == nil || item.Price == nil || !item.Price.IsPositive() || observed == nil {
		return nil
	}
	q := *item.Quote
	if q.Source == "" || q.PricedAt.IsZero() || q.PricedAt.After(*observed) {
		return nil
	}
	q.Price = *item.Price
	key, ok := legacyQuoteKey(run, item)
	if !ok {
		return nil
	}
	if legacyQuoteNeedsFX(key.Scope, q.Path) {
		q.Basis = legacyFXBasis(item, q, key.Scope, *observed)
		if q.Basis == nil {
			return nil
		}
	} else if item.Currency == "USD" && item.LocalPrice != nil && item.LocalPrice.Equal(q.Price) {
		q.Basis = &collection.PriceBasis{Currency: "USD", Price: q.Price, PricedAt: q.PricedAt}
	}
	return &priceobservations.Observation{
		Key: key, TargetAt: ref.TargetAt, Origin: priceobservations.Legacy, Quote: &q,
	}
}

func legacyQuoteKey(run *legacyRun, item legacyItem) (priceobservations.Key, bool) {
	key := priceobservations.Key{Instrument: instrumentKey(run.Scope.Provider, item), Scope: priceobservations.Shared}
	if item.Quote == nil || key.Instrument == "" {
		return key, false
	}
	q := item.Quote
	if strings.HasPrefix(q.Source, "OKX Spot book midpoint") {
		if run.Scope.Provider != "okx" || q.Path != item.Asset+"/USDT × USDT/USD" {
			return key, false
		}
		key.Scope = priceobservations.OKXFallback
	} else if strings.Contains(strings.ToLower(q.Source), "okx") {
		// 旧记录没有足够依据时，不把机构受限的价格推广到共享口径。
		return key, false
	}
	return key, true
}

func legacyQuoteNeedsFX(scope priceobservations.Scope, path string) bool {
	return scope == priceobservations.OKXFallback || strings.Contains(path, " × ") || strings.Contains(path, " ÷ ")
}

func instrumentKey(provider string, item legacyItem) string {
	if item.Asset == "" {
		return ""
	}
	return (holdings.Item{
		Asset: item.Asset, Class: item.Class, Symbol: item.Symbol,
		AssetKind: item.Kind, InstrumentID: item.InstrumentID, Market: item.Market,
	}).InstrumentKey(provider)
}

// Only an explicit old valuation failure supplies failure evidence. A missing
// converted price by itself is insufficient to identify the failed path.
func legacyQuoteFailure(ref BatchRef, run *legacyRun, item legacyItem) *priceobservations.Observation {
	instrument := instrumentKey(run.Scope.Provider, item)
	if instrument == "" || item.Quantity.IsZero() || item.Price != nil {
		return nil
	}
	for _, reason := range run.Metadata.Reasons {
		if reason == item.Asset+" 缺少合格 USD 报价" {
			return &priceobservations.Observation{
				Key:      priceobservations.Key{Instrument: instrument, Scope: priceobservations.Shared},
				TargetAt: ref.TargetAt, Origin: priceobservations.Legacy, Reason: priceobservations.LegacyMissingUSD,
			}
		}
	}
	return nil
}

func legacyFXBasis(item legacyItem, q collection.Quote, scope priceobservations.Scope, observed time.Time) *collection.PriceBasis {
	// 只有合成时点严格早于汇率腿，才能从旧字段确认原报价时点。
	if item.LocalPrice == nil || !item.LocalPrice.IsPositive() || item.FX == nil || !item.FX.IsPositive() ||
		item.FXAt == nil || !q.PricedAt.Before(*item.FXAt) || item.FXAt.After(observed) ||
		!item.LocalPrice.Mul(*item.FX).Equal(q.Price) || (item.Currency != "USDT" && item.Currency != "USDC") {
		return nil
	}
	currency := item.Currency
	if q.Path != item.Asset+"/"+currency+" × "+currency+"/USD" {
		return nil
	}
	market := ""
	fxMarket := ""
	if strings.HasPrefix(item.FXSource, "Binance.com Spot ") {
		fxMarket = "binance_spot"
	}
	if scope == priceobservations.OKXFallback {
		if currency != "USDT" || fxMarket == "" {
			return nil
		}
		market = "okx_spot"
	} else if strings.HasPrefix(q.Source, "Binance.com Spot ") {
		market = "binance_spot"
	}
	return &collection.PriceBasis{Market: market, Currency: currency, Price: *item.LocalPrice, PricedAt: q.PricedAt,
		FX: &collection.FXBasis{Currency: currency, Rate: *item.FX, Source: item.FXSource, Market: fxMarket, PricedAt: *item.FXAt}}
}
