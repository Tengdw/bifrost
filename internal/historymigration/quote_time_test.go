package historymigration

import (
	"testing"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

func TestHistoricalQuoteTimeTolerance(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 900000388, time.UTC)
	quote := func(ts time.Time) *collection.Quote {
		return &collection.Quote{
			Source: "synthetic", Price: decimal.NewFromInt(2), PricedAt: ts,
			Basis: &collection.PriceBasis{PricedAt: ts, FX: &collection.FXBasis{Rate: decimal.NewFromInt(1), PricedAt: ts}},
		}
	}
	a := quote(at)
	for _, delta := range []time.Duration{-388, 0, time.Second - 1, time.Second, time.Second + 1} {
		b := quote(at.Add(delta))
		want := delta < time.Second
		if matchingQuote(a, b) != want || matchingQuote(b, a) != want {
			t.Errorf("unexpected match for delta %v in either direction, want %v", delta, want)
		}
	}
	for name, change := range map[string]func(*collection.Quote){
		"price":   func(q *collection.Quote) { q.Price = decimal.NewFromInt(3) },
		"source":  func(q *collection.Quote) { q.Source = "other" },
		"receipt": func(q *collection.Quote) { q.ReceivedAt = at },
		"basis":   func(q *collection.Quote) { q.Basis.PricedAt = at.Add(-time.Second) },
		"fx":      func(q *collection.Quote) { q.Basis.FX.PricedAt = at.Add(time.Second) },
		"rate":    func(q *collection.Quote) { q.Basis.FX.Rate = decimal.NewFromInt(2) },
	} {
		b := quote(at.Truncate(time.Microsecond))
		change(b)
		if matchingQuote(a, b) {
			t.Errorf("missed %s conflict", name)
		}
	}
}
