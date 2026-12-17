// Package priceobservations resolves and stores account-independent market observations.
package priceobservations

import (
	"context"
	"errors"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
)

type Scope string

const (
	Shared      Scope = "shared"
	OKXFallback Scope = "okx_usdt_fallback"
)

type Origin string

const (
	Live     Origin = "live"
	Legacy   Origin = "legacy"
	Backfill Origin = "backfill"
)

type Reason string

const (
	LegacyMissingUSD        Reason = "legacy_usd_quote_unavailable"
	MissingQuote            Reason = "no_eligible_market_quote"
	MissingFX               Reason = "no_eligible_usd_conversion"
	MissingEquity           Reason = "no_eligible_equity_quote"
	SourceFailed            Reason = "price_source_failed"
	TimedOut                Reason = "price_source_timeout"
	PermissionDenied        Reason = "price_source_permission_denied"
	EquitySessionUnverified Reason = "equity_session_unverified"
	EquitySessionNoTrades   Reason = "equity_session_no_trades"
)

type Key struct {
	Instrument string
	Scope      Scope
}

// Observation represents either an applicable quote or a failure with a controlled reason.
type Observation struct {
	Key
	TargetAt    time.Time
	AttemptedAt time.Time
	Origin      Origin
	Quote       *collection.Quote
	Reason      Reason
}

type Request struct {
	Instrument string
	Asset      string // Equity uses the canonical symbol without the EQ_ prefix.
	Class      string
	Provider   string
	TargetAt   time.Time
	AsOf       time.Time // Latest market time accepted for this acquisition.
	// OKXFallbackOnly is for closing backfill. It may use cached FX during shared cooldown.
	OKXFallbackOnly bool
}

type EquitySource interface {
	LiveQuote(context.Context, string, time.Time) (collection.Quote, bool, error)
}

type targetEquitySource interface {
	LiveQuoteAt(ctx context.Context, symbol string, target, asOf time.Time) (collection.Quote, bool, error)
}

// EquityFailureReason classifies unavailable equity evidence for live and closing observations.
func EquityFailureReason(err error) Reason {
	switch holdingrequest.Classified(err).Code {
	case holdingrequest.Timeout, holdingrequest.WindowExpired:
		return TimedOut
	case holdingrequest.PermissionDenied:
		return PermissionDenied
	}
	switch {
	case errors.Is(err, collection.ErrEquitySessionUnverified):
		return EquitySessionUnverified
	case errors.Is(err, collection.ErrEquitySessionNoTrades):
		return EquitySessionNoTrades
	default:
		return SourceFailed
	}
}

// ResolveLive emits a shared result and, only if requested and needed, an OKX-specific result.
// All market data is obtained through the supplied book or equity source.
func ResolveLive(ctx context.Context, book *collection.PriceBook, equity EquitySource, r Request) ([]Observation, error) {
	if r.Instrument == "" || r.Asset == "" || r.TargetAt.IsZero() || r.AsOf.Before(r.TargetAt) {
		return nil, errors.New("invalid price request")
	}
	if r.Class != "us_equity" && r.Provider != "binance" && r.Provider != "okx" {
		return nil, errors.New("unsupported spot price provider")
	}
	shared := Observation{Key: Key{Instrument: r.Instrument, Scope: Shared}, TargetAt: r.TargetAt, AttemptedAt: r.AsOf, Origin: Live}
	if r.Class == "us_equity" {
		shared.Reason = MissingEquity
		q, ok := book.Resolve(r.Asset, r.Class, r.AsOf)
		if equity != nil {
			var err error
			if source, targetAware := equity.(targetEquitySource); targetAware {
				q, ok, err = source.LiveQuoteAt(ctx, r.Asset, r.TargetAt, r.AsOf)
			} else {
				q, ok, err = equity.LiveQuote(ctx, r.Asset, r.AsOf)
			}
			if err != nil {
				shared.Reason = EquityFailureReason(err)
				return []Observation{shared}, nil
			}
		}
		eligibilityAt := r.AsOf
		if !q.SelectedAt.IsZero() {
			eligibilityAt = q.SelectedAt
		}
		if ok && q.ApplicableEquityPrice(eligibilityAt) {
			q = q.WithUSDBasis("us_equity")
			shared.Quote, shared.Reason = &q, ""
		}
		return []Observation{shared}, nil
	}

	if q, ok := book.Resolve(r.Asset, r.Class, r.AsOf); ok {
		shared.Quote = &q
		return []Observation{shared}, nil
	}
	shared.Reason = spotFailure(book, r, false)
	if r.Provider != "okx" {
		return []Observation{shared}, nil
	}

	fallback := Observation{Key: Key{Instrument: r.Instrument, Scope: OKXFallback}, TargetAt: r.TargetAt, AttemptedAt: r.AsOf, Origin: Live}
	if q, ok := book.ResolveOKX(r.Asset, r.Class, r.AsOf); ok {
		fallback.Quote = &q
	} else {
		fallback.Reason = spotFailure(book, r, true)
	}
	return []Observation{shared, fallback}, nil
}

func spotFailure(book *collection.PriceBook, r Request, okxOnly bool) Reason {
	if book.HasSpotPrice(r.Asset, r.AsOf, okxOnly) {
		return MissingFX
	}
	return MissingQuote
}
