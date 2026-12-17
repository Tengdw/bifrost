package priceobservations_test

import (
	"context"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
	"github.com/shopspring/decimal"
)

func TestResolveLiveKeepsPartialPricesAndRestrictsOKXFallback(t *testing.T) {
	at := time.Date(2026, 12, 13, 15, 45, 0, 0, time.UTC)
	spot := collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic spot", PricedAt: at, ReceivedAt: at}
	fx := collection.Quote{Price: decimal.New(98, -2), Source: "synthetic FX", PricedAt: at, ReceivedAt: at}
	withFX := collection.FreezeStablePrices(map[string]collection.Quote{"BTC": spot}, nil, &fx, nil).
		WithOKXUSDT(map[string]collection.Quote{"OKB": spot})
	noFX := collection.FreezeStablePrices(map[string]collection.Quote{"BTC": spot}, nil, nil, nil)
	for _, tt := range []struct {
		name, provider, asset string
		book                  *collection.PriceBook
		want                  []priceobservations.Observation
	}{
		{"Binance BTC", "binance", "BTC", withFX, []priceobservations.Observation{{Key: priceobservations.Key{Scope: priceobservations.Shared}, Quote: &collection.Quote{Price: decimal.NewFromInt(98)}}}},
		{"OKX BTC shares Binance quote", "okx", "BTC", withFX, []priceobservations.Observation{{Key: priceobservations.Key{Scope: priceobservations.Shared}, Quote: &collection.Quote{Price: decimal.NewFromInt(98)}}}},
		{"OKX OKB fallback", "okx", "OKB", withFX, []priceobservations.Observation{
			{Key: priceobservations.Key{Scope: priceobservations.Shared}, Reason: priceobservations.MissingQuote},
			{Key: priceobservations.Key{Scope: priceobservations.OKXFallback}, Quote: &collection.Quote{Price: decimal.NewFromInt(98)}},
		}},
		{"Binance cannot use OKX OKB", "binance", "OKB", withFX, []priceobservations.Observation{{Key: priceobservations.Key{Scope: priceobservations.Shared}, Reason: priceobservations.MissingQuote}}},
		{"no USD conversion", "binance", "BTC", noFX, []priceobservations.Observation{{Key: priceobservations.Key{Scope: priceobservations.Shared}, Reason: priceobservations.MissingFX}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			key := "crypto:" + tt.asset
			got, err := priceobservations.ResolveLive(t.Context(), tt.book, nil, priceobservations.Request{
				Instrument: key, Asset: tt.asset, Provider: tt.provider, TargetAt: at, AsOf: at,
			})
			if err != nil || len(got) != len(tt.want) {
				t.Fatalf("observations = %+v, %v", got, err)
			}
			for i, want := range tt.want {
				result := got[i]
				if result.Key != (priceobservations.Key{Instrument: key, Scope: want.Key.Scope}) || result.Reason != want.Reason ||
					(result.Quote == nil) != (want.Quote == nil) ||
					(want.Quote != nil && (!want.Quote.Price.Equal(result.Quote.Price) || result.Quote.Basis.FX.Rate.String() != "0.98")) {
					t.Fatalf("observation %d = %+v, quote %+v", i, result, result.Quote)
				}
			}
		})
	}
}

type equitySource struct{ quote collection.Quote }

func (s equitySource) LiveQuote(context.Context, string, time.Time) (collection.Quote, bool, error) {
	return s.quote, true, nil
}

func TestResolveLiveAcceptsOnlyApplicableEquityQuotes(t *testing.T) {
	at := time.Date(2026, 12, 13, 15, 45, 0, 0, time.UTC)
	closeAt := time.Date(2026, 12, 11, 21, 0, 0, 0, time.UTC)
	request := priceobservations.Request{Instrument: "instrument:US:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: at, AsOf: at}
	quote := collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic close", Path: "MU/USD", PricedAt: closeAt, ReceivedAt: at, TradingDay: "2026-12-11", VerifiedClose: true}
	got, err := priceobservations.ResolveLive(t.Context(), nil, equitySource{quote}, request)
	if err != nil || len(got) != 1 || got[0].Quote == nil || !got[0].Quote.VerifiedClose || got[0].Quote.Basis.Currency != "USD" || !got[0].Quote.Basis.PricedAt.Equal(closeAt) {
		t.Fatalf("weekend close = %+v, %v", got, err)
	}
	quote.VerifiedClose = false
	got, err = priceobservations.ResolveLive(t.Context(), nil, equitySource{quote}, request)
	if err != nil || len(got) != 1 || got[0].Quote != nil || got[0].Reason != priceobservations.MissingEquity {
		t.Fatalf("unverified close = %+v, %v", got, err)
	}
}
