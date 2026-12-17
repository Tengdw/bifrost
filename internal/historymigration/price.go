package historymigration

import (
	"strings"
	"time"

	"bifrost/internal/collection"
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
	instrument := instrumentKey(run.Scope.Provider, item)
	if instrument == "" {
		return nil
	}

	scope := priceobservations.Shared
	if strings.HasPrefix(q.Source, "OKX Spot book midpoint") {
		if run.Scope.Provider != "okx" || q.Path != item.Asset+"/USDT × USDT/USD" {
			return nil
		}
		scope = priceobservations.OKXFallback
	} else if strings.Contains(strings.ToLower(q.Source), "okx") {
		// 旧记录没有足够依据时，不把机构受限的价格推广到共享口径。
		return nil
	}
	if scope == priceobservations.Shared && item.Currency == "USD" &&
		item.LocalPrice != nil && item.LocalPrice.Equal(q.Price) {
		q.Basis = &collection.PriceBasis{Currency: "USD", Price: q.Price, PricedAt: q.PricedAt}
	} else if b := legacyFXBasis(item, q, scope, *observed); b != nil {
		q.Basis = b
	}
	return &priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: instrument, Scope: scope},
		TargetAt: ref.TargetAt, Origin: priceobservations.Legacy, Quote: &q,
	}
}

func instrumentKey(provider string, item legacyItem) string {
	switch {
	case item.InstrumentID != "":
		return "instrument:" + item.InstrumentID
	case item.Kind == "cash" || item.Asset == "USD":
		return "cash:" + item.Asset
	case provider == "binance" && item.Class == "us_equity" && item.Kind == "" && item.Market == "":
		ticker := strings.TrimPrefix(item.Asset, "EQ_")
		if item.Symbol != nil && *item.Symbol != "" {
			ticker = *item.Symbol
		}
		return "legacy:us_equity:" + ticker
	case item.Kind == "crypto" || (item.Class == "other" && item.Kind == "" && item.Market == ""):
		return "crypto:" + item.Asset
	default:
		return ""
	}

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
