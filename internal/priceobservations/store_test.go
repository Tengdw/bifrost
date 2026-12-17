package priceobservations_test

import (
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestStoreSharesReplaysAndReadsPricesAsOf(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := priceobservations.NewStore(pool)
	first := time.Date(2026, 12, 13, 15, 30, 0, 0, time.UTC)
	next := first.Add(15 * time.Minute)
	instrument := "synthetic:BTC:" + uuid.NewString()
	spot := collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic spot", PricedAt: first, ReceivedAt: first}
	fx := collection.Quote{Price: decimal.New(98, -2), Source: "synthetic FX", PricedAt: first, ReceivedAt: first}
	book := collection.FreezeStablePrices(map[string]collection.Quote{"BTC": spot}, nil, &fx, nil)
	makeLive := func(provider string, at time.Time, book *collection.PriceBook) priceobservations.Observation {
		t.Helper()
		got, err := priceobservations.ResolveLive(ctx, book, nil, priceobservations.Request{
			Instrument: instrument, Asset: "BTC", Provider: provider, TargetAt: at, AsOf: at,
		})
		if err != nil || len(got) != 1 {
			t.Fatalf("observations: %+v, %v", got, err)
		}
		return got[0]
	}
	write := func(obs priceobservations.Observation, want bool) {
		t.Helper()
		changed, err := store.Write(ctx, obs)
		if err != nil || changed != want {
			t.Fatalf("write %s %s changed=%v expected=%v, err=%v", obs.Scope, obs.TargetAt, changed, want, err)
		}
	}
	binance := makeLive("binance", first, book)
	okx := makeLive("okx", first, book)
	write(binance, true)
	write(okx, false)
	write(binance, false)
	write(makeLive("binance", next, nil), true)
	spot.PricedAt, spot.ReceivedAt = next, next
	fx.PricedAt, fx.ReceivedAt = next.Add(time.Second), next.Add(time.Second)
	book = collection.FreezeStablePrices(map[string]collection.Quote{"BTC": spot}, nil, &fx, nil)
	later, err := priceobservations.ResolveLive(ctx, book, nil, priceobservations.Request{
		Instrument: instrument, Asset: "BTC", Provider: "binance", TargetAt: next, AsOf: next.Add(2 * time.Second),
	})
	if err != nil || len(later) != 1 {
		t.Fatalf("later observation: %+v, %v", later, err)
	}
	write(later[0], true)
	write(later[0], false)

	checkAt := func(cutoff, target time.Time) {
		t.Helper()
		got, err := store.LatestQuote(ctx, binance.Key, cutoff)
		if err != nil || got == nil || !got.TargetAt.Equal(target) || got.Quote.Price.String() != "98" ||
			got.Quote.Basis.Market != "binance_spot" || got.Quote.Basis.Currency != "USDT" ||
			got.Quote.Basis.Price.String() != "100" || !got.Quote.Basis.PricedAt.Equal(target) ||
			!got.Quote.Basis.ReceivedAt.Equal(target) || got.Quote.Basis.FX.Rate.String() != "0.98" ||
			got.Quote.Basis.FX.Source != "synthetic FX" || got.Quote.Source != "synthetic spot × synthetic FX" ||
			got.Quote.Path != "BTC/USDT × USDT/USD" {
			t.Fatalf("price as of %s: %+v, %v", cutoff, got, err)
		}
	}
	checkAt(first, first)
	checkAt(next, first)
	checkAt(next.Add(time.Second), next)
	before, err := store.LatestQuote(ctx, binance.Key, first.Add(-time.Second))
	if err != nil || before != nil {
		t.Fatalf("future price reached earlier cutoff: %+v, %v", before, err)
	}
	third := next.Add(15 * time.Minute)
	spot.PricedAt, spot.ReceivedAt = third, third
	fx.PricedAt, fx.ReceivedAt = third, third
	okxOnly := collection.FreezeStablePrices(nil, nil, &fx, nil).WithOKXUSDT(map[string]collection.Quote{"BTC": spot})
	routes, err := priceobservations.ResolveLive(ctx, okxOnly, nil, priceobservations.Request{
		Instrument: instrument, Asset: "BTC", Provider: "okx", TargetAt: third, AsOf: third,
	})
	if err != nil || len(routes) != 2 {
		t.Fatalf("OKX-only observations: %+v, %v", routes, err)
	}
	for _, route := range routes {
		write(route, true)
	}
	for _, want := range []struct {
		provider string
		scope    priceobservations.Scope
		target   time.Time
	}{
		{"binance", priceobservations.Shared, next},
		{"okx", priceobservations.OKXFallback, third},
	} {
		got, err := store.LatestQuoteForProvider(ctx, instrument, want.provider, third)
		if err != nil || got == nil || got.Scope != want.scope || !got.TargetAt.Equal(want.target) {
			t.Fatalf("provider %s read: %+v, %v", want.provider, got, err)
		}
	}

	failed, err := store.LatestFailure(ctx, binance.Key, next)
	if err != nil || failed == nil || failed.Reason != priceobservations.MissingQuote || failed.Quote != nil {
		t.Fatalf("original missing-price observation: %+v, %v", failed, err)
	}
}

func TestVerifiedCloseCannotCarryIntoNextRegularSession(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// Friday closed at 16:00 EST, then Monday opens at 09:30 EDT.
	closeAt := time.Date(2026, 3, 6, 21, 0, 0, 0, time.UTC)
	nextOpen := time.Date(2026, 3, 9, 13, 30, 0, 0, time.UTC)
	store := priceobservations.NewStore(pool)
	key := priceobservations.Key{Instrument: "synthetic:MU:" + uuid.NewString(), Scope: priceobservations.Shared}
	quote := (collection.Quote{Price: decimal.NewFromInt(90), PricedAt: closeAt, ReceivedAt: closeAt,
		Source: "longbridge-daily-close", Path: "MU/USD", TradingDay: "2026-03-06", VerifiedClose: true}).WithUSDBasis("us_equity")
	if _, err := store.Write(ctx, priceobservations.Observation{
		Key: key, TargetAt: closeAt, AttemptedAt: closeAt, Origin: priceobservations.Live, Quote: &quote,
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at       time.Time
		eligible bool
	}{{nextOpen.Add(-time.Second), true}, {nextOpen, false}, {nextOpen.Add(15 * time.Minute), false}} {
		got, err := store.QuoteAt(ctx, key.Instrument, "binance", "us_equity", tc.at, tc.at)
		if err != nil || (got != nil) != tc.eligible {
			t.Errorf("at %s got quote %v, error %v, want eligible %v", tc.at, got != nil, err, tc.eligible)
		}
	}
}

func TestEquityQuoteExpiresDuringSameQuarter(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := priceobservations.NewStore(pool)
	at := time.Date(2026, 3, 6, 15, 0, 0, 0, time.UTC) // 10:00 New York
	for _, origin := range []priceobservations.Origin{priceobservations.Live, priceobservations.Legacy, priceobservations.Backfill} {
		t.Run(string(origin), func(t *testing.T) {
			key := priceobservations.Key{Instrument: "synthetic:MU:" + uuid.NewString(), Scope: priceobservations.Shared}
			quote := (collection.Quote{Price: decimal.NewFromInt(90), PricedAt: at, ReceivedAt: at,
				Source: "synthetic intraday", Path: "MU/USD", TradingDay: "2026-03-06", MarketOpen: true}).WithUSDBasis("us_equity")
			if origin != priceobservations.Legacy {
				quote.ValidBefore = at.Add(6 * time.Hour)
			}
			if _, err := store.Write(ctx, priceobservations.Observation{
				Key: key, TargetAt: at, AttemptedAt: at, Origin: origin, Quote: &quote,
			}); err != nil {
				t.Fatal(err)
			}
			for _, check := range []struct {
				asOf time.Time
				want bool
			}{{at.Add(5 * time.Minute), true}, {at.Add(5*time.Minute + time.Second), false}, {at.AddDate(0, 0, 3), false}} {
				got, err := store.QuoteAt(ctx, key.Instrument, "binance", "us_equity", at, check.asOf)
				if err != nil || (got != nil) != check.want {
					t.Errorf("at %s got eligible %v, error %v, want %v", check.asOf, got != nil, err, check.want)
				}
			}
			if got, err := store.QuoteAtTarget(ctx, key, at); err != nil || got == nil {
				t.Fatalf("original quote lost from reconciliation: %v, %v", got != nil, err)
			}
		})
	}
}
