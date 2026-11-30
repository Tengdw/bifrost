package binance

import (
	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
	"time"
)

type PriceBook = collection.PriceBook
type Quote = collection.Quote

func FreezePrices(direct, usdt map[string]Quote, fx *Quote) *PriceBook {
	return collection.FreezePrices(direct, usdt, fx)
}
func FreezeStablePrices(usdt, usdc map[string]Quote, usdtUSD, usdcUSD *Quote) *PriceBook {
	return collection.FreezeStablePrices(usdt, usdc, usdtUSD, usdcUSD)
}
func EquityMidpoint(bid, ask decimal.Decimal, at time.Time, source string) (Quote, bool) {
	return collection.EquityMidpoint(bid, ask, at, source)
}
