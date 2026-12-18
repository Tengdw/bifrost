package priceobservations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"bifrost/internal/collection"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"
)

// DB accepts a PostgreSQL pool or the caller's transaction.
type DB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type Store struct{ db DB }

func NewStore(db DB) Store { return Store{db: db} }

// Write returns whether this call inserted or promoted a result. Replay of the
// same origin keeps the first result at the key. Originals and historical replacements retain
// their separate evidence. Reads prefer an eligible original over a backfill.
func (s Store) Write(ctx context.Context, o Observation) (bool, error) {
	if !o.Key.valid() || o.TargetAt.IsZero() || !o.Origin.valid() ||
		(o.Origin != Legacy && o.AttemptedAt.Before(o.TargetAt)) {
		return false, errors.New("invalid price observation identity or time")
	}
	if o.Quote == nil {
		if !o.Reason.valid() {
			return false, errors.New("price failure requires a controlled reason")
		}
		tag, err := s.db.Exec(ctx, `INSERT INTO bifrost.price_observation_failures
			(instrument,scope,target_at,attempted_at,origin,reason)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,
			o.Instrument, o.Scope, o.TargetAt, optionalTime(o.AttemptedAt), o.Origin, o.Reason)
		if err != nil {
			return false, fmt.Errorf("save price observation failure: %w", err)
		}
		return tag.RowsAffected() != 0, nil
	}
	return s.writeQuote(ctx, o)
}

func (s Store) writeQuote(ctx context.Context, o Observation) (bool, error) {
	q := o.Quote
	b := q.Basis
	if b == nil && o.Origin == Legacy {
		// Some old observations only retain a verified USD unit price.
		b = &collection.PriceBasis{Price: q.Price, PricedAt: q.PricedAt, ReceivedAt: q.ReceivedAt}
	}
	if o.Reason != "" || q.Source == "" || (o.Origin != Legacy && q.Path == "") ||
		(!q.ValidBefore.IsZero() && !q.ValidBefore.After(q.PricedAt)) || !o.validBasis(b) ||
		(q.EquityFallback != "" && (q.TradingDay == "" || q.ValidBefore.IsZero() || q.MarketOpen ||
			b.Currency != "USD" || b.FX != nil || q.SourceSession == "" ||
			!o.TargetAt.Before(q.ValidBefore) || b.PricedAt.After(o.TargetAt))) ||
		(q.SourceSession.IsExtended() && (q.TradingDay == "" || q.ValidBefore.IsZero() ||
			q.MarketOpen || q.VerifiedClose || b.Currency != "USD" || b.FX != nil ||
			!o.TargetAt.Before(q.ValidBefore) || b.PricedAt.After(o.TargetAt))) {
		return false, errors.New("invalid price basis")
	}
	fx := b.FX
	var fxRate any
	if fx == nil {
		fx = &collection.FXBasis{}
	} else {
		fxRate = fx.Rate.String()
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO bifrost.price_observations AS saved
		(instrument,scope,target_at,attempted_at,origin,source,path,market,quote_currency,
		reference_price,market_at,received_at,fx_currency,fx_rate,fx_source,fx_market,
		fx_market_at,fx_received_at,inverse,trading_day,market_open,verified_close,valid_before,source_session,equity_fallback,selected_at)
		VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),
		$10::text::numeric,$11,$12,NULLIF($13,''),$14::text::numeric,NULLIF($15,''),NULLIF($16,''),
		$17,$18,$19,NULLIF($20,''),$21,$22,$23,NULLIF($24,''),NULLIF($25,''),$26)
		ON CONFLICT (instrument,scope,target_at,(origin = 'backfill')) DO UPDATE SET
		(attempted_at,origin,source,path,market,quote_currency,reference_price,market_at,received_at,
		fx_currency,fx_rate,fx_source,fx_market,fx_market_at,fx_received_at,inverse,trading_day,market_open,verified_close,valid_before,source_session,equity_fallback,selected_at)
		= (EXCLUDED.attempted_at,EXCLUDED.origin,EXCLUDED.source,EXCLUDED.path,EXCLUDED.market,
		EXCLUDED.quote_currency,EXCLUDED.reference_price,EXCLUDED.market_at,EXCLUDED.received_at,
		EXCLUDED.fx_currency,EXCLUDED.fx_rate,EXCLUDED.fx_source,EXCLUDED.fx_market,
		EXCLUDED.fx_market_at,EXCLUDED.fx_received_at,EXCLUDED.inverse,EXCLUDED.trading_day,EXCLUDED.market_open,EXCLUDED.verified_close,EXCLUDED.valid_before,EXCLUDED.source_session,EXCLUDED.equity_fallback,EXCLUDED.selected_at)
		WHERE saved.origin = 'legacy' AND EXCLUDED.origin = 'live'`,
		o.Instrument, o.Scope, o.TargetAt, optionalTime(o.AttemptedAt), o.Origin, q.Source, q.Path,
		b.Market, b.Currency, b.Price.String(), b.PricedAt, optionalTime(b.ReceivedAt), fx.Currency, fxRate,
		fx.Source, fx.Market, optionalTime(fx.PricedAt), optionalTime(fx.ReceivedAt), b.Inverse,
		q.TradingDay, q.MarketOpen, q.VerifiedClose, optionalTime(q.ValidBefore), q.SourceSession, q.EquityFallback, optionalTime(q.SelectedAt))
	if err != nil {
		return false, fmt.Errorf("save price observation: %w", err)
	}
	return tag.RowsAffected() != 0, nil
}

// LatestQuote returns the latest applicable observation for exactly this scope.
// Both the market quote and the FX leg must be at or before at. A later receipt
// time remains visible for historical backfill. A missing row returns nil.
func (s Store) LatestQuote(ctx context.Context, key Key, at time.Time) (*Observation, error) {
	return s.readQuote(ctx, key, "", at, at, false, false, false, false)
}

// LatestQuoteForProvider selects the latest applicable quote the provider can
// use. When both scopes are available at the same target, use the shared quote.
func (s Store) LatestQuoteForProvider(ctx context.Context, instrument, provider string, at time.Time) (*Observation, error) {
	return s.readQuote(ctx, Key{Instrument: instrument, Scope: Shared}, "", at, at, provider == "okx", false, false, false)
}

// QuoteAt enforces both the scheduled target and the actual valuation time.
func (s Store) QuoteAt(ctx context.Context, instrument, provider, class string, target, asOf time.Time) (*Observation, error) {
	return s.readQuote(ctx, Key{Instrument: instrument, Scope: Shared}, class, target, asOf, provider == "okx", true, false, false)
}

// ClosingEquityQuote reads a completed day's equity valuation. An exact live
// quote with a verified selection cutoff can have a later receipt than the close.
func (s Store) ClosingEquityQuote(ctx context.Context, instrument string, target time.Time) (*Observation, error) {
	return s.readQuote(ctx, Key{Instrument: instrument, Scope: Shared}, "us_equity", target, target, false, true, false, true)
}

// QuoteAtTarget returns the exact stored quote for reconciliation, including quotes
// ineligible for valuation because a market time is later or unverified.
func (s Store) QuoteAtTarget(ctx context.Context, key Key, at time.Time) (*Observation, error) {
	return s.readQuote(ctx, key, "", at, at, false, false, true, false)
}

func (s Store) readQuote(ctx context.Context, key Key, class string, at, asOf time.Time, includeOKX, bounded, exact, completedClosing bool) (*Observation, error) {
	if !key.valid() || at.IsZero() {
		return nil, errors.New("invalid price lookup")
	}
	filter := `AND (scope=$2 OR ($4 AND scope='okx_usdt_fallback'))
		AND target_at <= $3 AND market_at <= $5 AND (fx_market_at IS NULL OR fx_market_at <= $5)
		AND (valid_before IS NULL OR $5 < valid_before)
		AND (NOT verified_close OR valid_before IS NOT NULL OR market_at >= $7)
		AND NOT (origin='legacy' AND fx_market_at IS NULL AND
			(scope='okx_usdt_fallback' OR coalesce(path,'') LIKE '% × %' OR coalesce(path,'') LIKE '% ÷ %'))
		AND (NOT $6 OR origin='backfill' OR greatest(attempted_at,received_at,fx_received_at) IS NULL
		     OR greatest(attempted_at,received_at,fx_received_at) <= $5
             OR ($8 AND origin='live' AND scope='shared' AND market='us_equity' AND quote_currency='USD'
                 AND fx_rate IS NULL AND target_at=$3 AND selected_at=$3
                 AND valid_before IS NOT NULL AND trading_day IS NOT NULL
                 AND source_session IN ('regular','pre_market','post_market','overnight')))
		ORDER BY target_at DESC, (origin <> 'backfill') DESC, (scope='shared') DESC`
	args := []any{key.Instrument, key.Scope, at}
	if exact {
		filter = `AND scope=$2 AND target_at=$3 ORDER BY (origin <> 'backfill') DESC LIMIT 1`
	} else {
		// 仅收窄候选范围。无截止字段的收盘价至多跨周末，实际资格由 Go 判断。
		args = append(args, includeOKX, asOf, bounded, asOf.AddDate(0, 0, -4), completedClosing)
		if class != "" && class != "us_equity" {
			filter += " LIMIT 1"
		}
	}
	rows, err := s.db.Query(ctx, `SELECT scope,target_at,attempted_at,origin,source,COALESCE(path,''),
		COALESCE(market,''),COALESCE(quote_currency,''),reference_price::text,market_at,received_at,
		COALESCE(fx_currency,''),fx_rate::text,COALESCE(fx_source,''),COALESCE(fx_market,''),
		fx_market_at,fx_received_at,inverse,COALESCE(trading_day,''),market_open,verified_close,valid_before,COALESCE(source_session,''),COALESCE(equity_fallback,''),selected_at
		FROM bifrost.price_observations WHERE instrument=$1 `+filter, args...)
	if err != nil {
		return nil, fmt.Errorf("query price observations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		o, err := scanQuote(key, rows)
		if err != nil {
			return nil, err
		}
		q := o.Quote
		equity := class == "us_equity" || q.MarketOpen || q.VerifiedClose || q.TradingDay != "" ||
			(q.Basis != nil && q.Basis.Market == "us_equity") || strings.HasPrefix(key.Instrument, "legacy:us_equity:")
		if exact || !equity || q.ApplicableEquityPrice(asOf) {
			return o, nil
		}
	}
	return nil, rows.Err()
}

func scanQuote(key Key, row pgx.Row) (*Observation, error) {
	o := Observation{Key: key, Quote: &collection.Quote{}}
	q := o.Quote
	var basis collection.PriceBasis
	var fx collection.FXBasis
	var attempted, received, fxMarketAt, fxReceived, validBefore, selectedAt pgtype.Timestamptz
	var reference string
	var fxRate *string
	err := row.Scan(
		&o.Scope, &o.TargetAt, &attempted, &o.Origin, &q.Source, &q.Path, &basis.Market, &basis.Currency,
		&reference, &basis.PricedAt, &received, &fx.Currency, &fxRate, &fx.Source, &fx.Market,
		&fxMarketAt, &fxReceived, &basis.Inverse, &q.TradingDay, &q.MarketOpen, &q.VerifiedClose, &validBefore, &q.SourceSession, &q.EquityFallback, &selectedAt)
	if err != nil {
		return nil, fmt.Errorf("read price observation: %w", err)
	}
	basis.Price, err = decimal.NewFromString(reference)
	if err != nil {
		return nil, fmt.Errorf("read market price: %w", err)
	}
	o.AttemptedAt, basis.ReceivedAt = attempted.Time, received.Time
	q.ValidBefore, q.SelectedAt = validBefore.Time, selectedAt.Time
	q.PricedAt, q.ReceivedAt = basis.PricedAt, basis.ReceivedAt
	if fxRate != nil {
		fx.Rate, err = decimal.NewFromString(*fxRate)
		if err != nil {
			return nil, fmt.Errorf("read price FX rate: %w", err)
		}
		fx.PricedAt, fx.ReceivedAt = fxMarketAt.Time, fxReceived.Time
		basis.FX = &fx
		if fx.PricedAt.Before(q.PricedAt) {
			q.PricedAt = fx.PricedAt
		}
		if fx.ReceivedAt.After(q.ReceivedAt) {
			q.ReceivedAt = fx.ReceivedAt
		}
	}
	q.Price = basis.USDPrice()
	if basis.Currency != "" {
		q.Basis = &basis
	}
	return &o, nil
}

// LatestFailure reads diagnostic evidence independently of available quotes.
func (s Store) LatestFailure(ctx context.Context, key Key, at time.Time) (*Observation, error) {
	return s.failureAt(ctx, key, false, at, nil)
}

// FailureAt returns diagnostic evidence available to the provider at the valuation time.
func (s Store) FailureAt(ctx context.Context, instrument, provider string, target, asOf time.Time) (*Observation, error) {
	return s.failureAt(ctx, Key{Instrument: instrument, Scope: Shared}, provider == "okx", target, &asOf)
}

func (s Store) failureAt(ctx context.Context, key Key, includeOKX bool, at time.Time, asOf *time.Time) (*Observation, error) {
	if !key.valid() || at.IsZero() {
		return nil, errors.New("invalid price lookup")
	}
	o := Observation{Key: key}
	var attempted pgtype.Timestamptz
	err := s.db.QueryRow(ctx, `SELECT scope,target_at,attempted_at,origin,reason
		FROM bifrost.price_observation_failures
		WHERE instrument=$1 AND (scope=$2 OR ($4 AND scope='okx_usdt_fallback')) AND target_at <= $3
		  AND ($5::timestamptz IS NULL OR attempted_at IS NULL OR attempted_at <= $5 OR (origin='backfill' AND target_at=$3))
		ORDER BY target_at DESC, attempted_at DESC NULLS LAST, origin, scope LIMIT 1`,
		key.Instrument, key.Scope, at, includeOKX, asOf).Scan(&o.Scope, &o.TargetAt, &attempted, &o.Origin, &o.Reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read price observation failure: %w", err)
	}
	o.AttemptedAt = attempted.Time
	return &o, nil
}

func optionalTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
