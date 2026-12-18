package valuation

import (
	"context"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/shopspring/decimal"
)

const distributionReason = "cross_wallet_distribution_unverified"

type total struct {
	sum                       decimal.Decimal
	known, missing, estimated bool
}

func (t *total) add(value *decimal.Decimal, estimated bool) {
	t.estimated = t.estimated || estimated
	if value == nil {
		t.missing = true
		return
	}
	t.known = true
	t.sum = t.sum.Add(*value)
}

func (t *total) addGroup(group Totals) {
	t.add(group.SubtotalUSD, group.Estimated)
	t.missing = t.missing || group.AvailableUSD == nil
}

func (t total) result() Totals {
	result := Totals{Estimated: t.estimated, Quality: "unknown"}
	if !t.known {
		return result
	}
	result.SubtotalUSD = &t.sum
	if t.missing {
		result.Quality = "partial"
		return result
	}
	result.AvailableUSD = &t.sum
	result.Quality = "estimated"
	if !t.estimated {
		result.StrictUSD = &t.sum
		result.Quality = "complete"
	}
	return result
}

func isFresh(state quantity.WalletState, target time.Time) bool {
	return state.Latest != nil && state.Latest.State == quantity.Complete && state.Latest.TargetAt.Equal(target)
}

func quantitySource(state quantity.WalletState, target time.Time) Source {
	source := Source{State: Unknown, Reason: "quantity_never_confirmed"}
	if state.Latest != nil && state.Latest.State != quantity.Complete {
		// Observations can contain free-form diagnostic text. Publish a controlled
		// state code here and let latest-collection retain the raw evidence.
		source.Reason = "quantity_attempt_" + string(state.Latest.State)
		source.AttemptedAt = state.Latest.FinishedAt
		source.FailureReasons = quantityFailureReasons(*state.Latest)
		if len(source.FailureReasons) > 0 {
			source.FailureReason = source.FailureReasons[0]
		}
	}
	if state.Confirmed != nil {
		at := state.Confirmed.Observation
		source.SourceAt, source.TargetAt, source.ObservationID = at.ObservedAt, &at.TargetAt, at.ID
		if isFresh(state, target) {
			source.State, source.Reason = Observed, ""
		} else {
			if source.Reason == "quantity_never_confirmed" {
				source.Reason = "quantity_not_observed_at_target"
			}
			source.State = Carried
		}
	}
	return source
}

func quantityFailureReasons(attempt quantity.Attempt) []string {
	if len(attempt.FailureCodes) > 0 {
		return attempt.FailureCodes
	}
	// Older observations predate stored codes. Recognize only known messages.
	var codes []string
	for _, reason := range strings.Split(attempt.Reason, "；") {
		switch {
		case strings.HasSuffix(reason, "活期简单赚币总余额不可用"):
			codes = append(codes, collection.OKXFlexibleEarnBalanceInvalid)
		case strings.HasPrefix(reason, "OKX 定期简单赚币本金账单"), strings.HasSuffix(reason, "定期简单赚币本金为负，账单待核对"):
			codes = append(codes, collection.OKXFixedEarnPrincipalUnverified)
		default:
			if code := holdingrequest.RecordedFailureCode(reason); code != "" {
				codes = append(codes, code)
			}
		}
	}
	return codes
}

func holdingFrom(version quantity.Version, provider string) Holding {
	h := Holding{Identity: version.Identity, Class: version.Class, Symbol: version.Symbol, Quantity: &version.Quantity, Present: version.Present}
	if h.Class == "" {
		h.Class = "other"
	}
	h.InstrumentKey = h.item("").InstrumentKey(provider)
	return h
}

func (r reader) valueWallet(ctx context.Context, provider, name string, state quantity.WalletState, baseline *quantity.Snapshot, disputed distributionDisputes) (Wallet, error) {
	source := quantitySource(state, r.request.TargetAt)
	wallet := Wallet{Wallet: name, QuantitySource: source, Holdings: []Holding{}}
	if state.Confirmed == nil {
		wallet.Totals = total{}.result()
		return wallet, nil
	}
	var totals total
	totals.estimated = source.State == Carried
	for _, version := range state.Confirmed.Versions {
		h := holdingFrom(version, provider)
		d := disputed.forHolding(provider, name, h)
		if d.useBaseline {
			// 本轮成功记录仍保留。估值统一读取该标的的完整基线分布。
			totals.estimated = true
			continue
		}
		h.QuantitySource = source
		if !version.Quantity.IsZero() && d.latest.After(attemptTime(&state.Confirmed.Observation)) {
			h.Quantity = nil
			h.QuantitySource.State, h.QuantitySource.Reason = Unverified, distributionReason
		}
		if err := r.addHolding(ctx, &wallet, &totals, provider, h); err != nil {
			return Wallet{}, err
		}
	}
	if baseline != nil {
		at := baseline.Observation
		for _, version := range baseline.Versions {
			h := holdingFrom(version, provider)
			if !disputed.forHolding(provider, name, h).useBaseline {
				continue
			}
			h.QuantitySource = Source{State: Unverified, Reason: distributionReason, SourceAt: at.ObservedAt,
				TargetAt: &at.TargetAt, ObservationID: at.ID, AttemptedAt: source.AttemptedAt, FailureReason: source.FailureReason, FailureReasons: source.FailureReasons}
			if err := r.addHolding(ctx, &wallet, &totals, provider, h); err != nil {
				return Wallet{}, err
			}
		}
	}
	if !totals.known && !totals.missing {
		totals.add(&decimal.Zero, totals.estimated)
	}
	wallet.Totals = totals.result()
	return wallet, nil
}

func (r reader) addHolding(ctx context.Context, wallet *Wallet, totals *total, provider string, h Holding) error {
	switch {
	case h.Quantity == nil:
		h.PriceSource = Source{State: Unknown, Reason: distributionReason}
	case h.Quantity.IsZero():
		h.PriceSource, h.ValueUSD = Source{State: NotNeeded}, &decimal.Zero
	case h.Asset == "USD" && (h.Kind == "" || h.Kind == "cash") && h.Class == "other":
		h.PriceSource = Source{State: NotNeeded, Origin: "usd_identity"}
		one := decimal.NewFromInt(1)
		h.UnitUSD, h.ValueUSD = &one, h.Quantity
	default:
		selected, err := r.price(ctx, priceKey{h.InstrumentKey, provider, h.Class})
		if err != nil {
			return err
		}
		h.PriceSource = priceSource(selected, r.request.TargetAt)
		if selected.quote != nil {
			h.UnitUSD = &selected.quote.Quote.Price
			v := h.Quantity.Mul(*h.UnitUSD)
			h.ValueUSD = &v
		}
	}
	// 清仓版本保留在明细中。它不会把其余持仓全部缺价的已知小计变成零。
	if h.Present || h.ValueUSD == nil {
		totals.add(h.ValueUSD, h.estimated(r.request.TargetAt))
	}
	wallet.Holdings = append(wallet.Holdings, h)
	return nil
}

func (h Holding) estimated(target time.Time) bool {
	// 适用的美股回退价无过期告警。旧目标轮的观察仍不计为本轮实采。
	priorReference := (h.PriceSource.VerifiedClose || h.PriceSource.EquityFallback != "") &&
		h.PriceSource.TargetAt != nil && !h.PriceSource.TargetAt.Equal(target)
	return h.QuantitySource.State == Carried || h.QuantitySource.State == Unverified ||
		h.PriceSource.State == Carried || h.PriceSource.State == Backfilled || priorReference
}

func priceSource(selected priceSelection, target time.Time) Source {
	s := Source{State: Unknown, Reason: "price_never_observed"}
	f := selected.failure
	newerFailure := f != nil && (selected.quote == nil || f.TargetAt.After(selected.quote.TargetAt))
	if newerFailure {
		s.Reason, s.AttemptedAt = string(f.Reason), timePointer(f.AttemptedAt)
	}
	if selected.quote == nil {
		return s
	}
	o := selected.quote
	q := o.Quote
	s.State, s.Origin, s.QuoteSource, s.Path = Observed, string(o.Origin), q.Source, q.Path
	s.QuoteScope = string(o.Scope)
	if s.AttemptedAt == nil {
		s.AttemptedAt = timePointer(o.AttemptedAt)
	}
	s.SourceAt, s.TargetAt, s.ReceivedAt = timePointer(q.PricedAt), &o.TargetAt, timePointer(q.ReceivedAt)
	s.TradingDay, s.VerifiedClose, s.SourceSession = q.TradingDay, q.VerifiedClose, q.SourceSession
	s.EquityFallback = q.EquityFallback
	s.ValidBefore = timePointer(q.ValidBefore)
	if q.Basis != nil {
		s.MarketAt = timePointer(q.Basis.PricedAt)
		s.QuoteCurrency, s.ReferencePrice = q.Basis.Currency, &q.Basis.Price
		if q.Basis.FX != nil {
			fx := q.Basis.FX
			s.FXMarketAt = timePointer(fx.PricedAt)
			s.FXCurrency, s.FXRate, s.FXSource = fx.Currency, &fx.Rate, fx.Source
		}
	}
	switch {
	case !o.TargetAt.Equal(target) && (newerFailure || !q.VerifiedClose && q.EquityFallback == ""):
		s.State = Carried
		if s.Reason == "price_never_observed" {
			s.Reason = "price_not_observed_at_target"
		}
	case o.Origin == priceobservations.Backfill:
		s.State, s.Reason, s.AttemptedAt = Backfilled, "", timePointer(o.AttemptedAt)
	default:
		s.Reason = ""
	}
	return s
}

func timePointer(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}
