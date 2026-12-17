package priceobservations

import (
	"time"

	"bifrost/internal/collection"
)

func (k Key) valid() bool {
	return k.Instrument != "" && (k.Scope == Shared || k.Scope == OKXFallback)
}

func (o Origin) valid() bool { return o == Live || o == Legacy || o == Backfill }

func (r Reason) valid() bool {
	switch r {
	case MissingQuote, MissingFX, MissingEquity, SourceFailed, TimedOut, LegacyMissingUSD,
		PermissionDenied, EquitySessionUnverified, EquitySessionNoTrades:
		return true
	default:
		return false
	}
}

func (o Observation) validBasis(b *collection.PriceBasis) bool {
	if b == nil || !b.Price.IsPositive() || b.PricedAt.IsZero() {
		return false
	}
	if o.Origin != Legacy && (b.Market == "" || b.Currency == "" || b.ReceivedAt.Before(b.PricedAt)) {
		return false
	}
	if b.Market != "" && (o.Scope == OKXFallback) != (b.Market == "okx_spot") {
		return false
	}
	if !o.permitsMarketTime(b.PricedAt) {
		return false
	}
	if b.FX == nil {
		return !b.Inverse && ((b.Currency == "USD" && o.Scope == Shared) ||
			(o.Origin == Legacy && b.Currency == ""))
	}
	fx := b.FX
	if !fx.Rate.IsPositive() || fx.PricedAt.IsZero() || fx.Currency == "" ||
		!o.permitsMarketTime(fx.PricedAt) ||
		(o.Origin != Legacy && (fx.Source == "" || fx.Market == "" || fx.ReceivedAt.Before(fx.PricedAt))) {
		return false
	}
	if o.Scope == OKXFallback && (b.Inverse || b.Currency != "USDT" || fx.Market != "binance_spot") {
		return false
	}
	if b.Inverse {
		return fx.Currency != b.Currency
	}
	return b.Currency != "USD" && fx.Currency == b.Currency
}

func (o Observation) permitsMarketTime(at time.Time) bool {
	switch o.Origin {
	case Live:
		return !at.After(o.AttemptedAt)
	case Backfill:
		return !at.After(o.TargetAt)
	default:
		return true
	}
}
