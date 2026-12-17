package collection_test

import (
	"testing"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

func TestPriceBookRetainsMarketAndConversionBasis(t *testing.T) {
	at := time.Date(2026, 1, 7, 5, 45, 0, 0, time.UTC)
	marketAt := at.Add(-time.Second)
	fxAt := at.Add(-2 * time.Second)
	spot := collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic spot", PricedAt: marketAt, ReceivedAt: at}
	fx := collection.Quote{Price: decimal.New(98, -2), Source: "synthetic FX", PricedAt: fxAt, ReceivedAt: marketAt}
	book := collection.FreezeStablePrices(map[string]collection.Quote{"BTC": spot}, nil, &fx, nil)
	quote, ok := book.Resolve("BTC", "other", at)
	if !ok || quote.Price.String() != "98" || quote.Basis == nil || quote.Basis.Market != "binance_spot" ||
		quote.Basis.Currency != "USDT" || quote.Basis.Price.String() != "100" || !quote.Basis.PricedAt.Equal(marketAt) ||
		!quote.Basis.ReceivedAt.Equal(at) || quote.Basis.FX == nil || quote.Basis.FX.Rate.String() != "0.98" ||
		!quote.Basis.FX.PricedAt.Equal(fxAt) || !quote.Basis.FX.ReceivedAt.Equal(marketAt) {
		t.Fatalf("quote lost its source legs: %+v, %+v", quote, quote.Basis)
	}
}
