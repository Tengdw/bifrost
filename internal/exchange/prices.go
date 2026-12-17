package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

const binanceMarket = "https://api.binance.com"

type spotSymbol struct {
	Symbol, BaseAsset, QuoteAsset, Status string
	IsSpotTradingAllowed                  bool
}

type bookTicker struct {
	Symbol, BidPrice, BidQty, AskPrice, AskQty string
}

// LoadPrices 为一次采集并行读取公开行情，保留各源可用的报价供估值。
func LoadPrices(ctx context.Context, client *http.Client) *collection.PriceBook {
	if client == nil {
		client = Client()
	}
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var symbols struct{ Symbols []spotSymbol }
	var tickers []bookTicker
	var bookAt, bookReceivedAt time.Time
	var wg sync.WaitGroup
	wg.Go(func() {
		_, err := getPublicPriceData(ctx, &public, binanceMarket+"/api/v3/exchangeInfo?permissions=SPOT&showPermissionSets=false&symbolStatus=TRADING", &symbols)
		if err != nil {
			symbols.Symbols = nil
			slog.WarnContext(ctx, "Binance spot symbols unavailable", "error", err)
		}
	})
	wg.Go(func() {
		var err error
		bookAt, err = loadOrderBook(ctx, &public, &tickers)
		bookReceivedAt = time.Now().UTC()
		if err != nil {
			tickers = nil
			slog.WarnContext(ctx, "Binance spot order book unavailable", "error", err)
		}
	})
	wg.Wait()

	return freezeSpotQuotes(symbols.Symbols, tickers, bookAt, bookReceivedAt)
}

func loadOrderBook(ctx context.Context, client *http.Client, tickers *[]bookTicker) (time.Time, error) {
	// 盘口是内存快照。用请求起始时间记录观察，遇到较早的缓存时间则沿用它。
	started := time.Now().UTC()
	header, err := getPublicPriceData(ctx, client, binanceMarket+"/api/v3/ticker/bookTicker?symbolStatus=TRADING", tickers)
	if err != nil {
		return time.Time{}, err
	}
	observed := started
	if date, err := http.ParseTime(header.Get("Date")); err == nil && date.Before(observed) {
		observed = date
	}
	if rawAge := header.Get("Age"); rawAge != "" {
		seconds, err := strconv.ParseUint(rawAge, 10, 32)
		if err != nil {
			return time.Time{}, errors.New("invalid order book cache age")
		}
		if cachedAt := started.Add(-time.Duration(seconds) * time.Second); cachedAt.Before(observed) {
			observed = cachedAt
		}
	}
	return observed, nil
}

func freezeSpotQuotes(symbols []spotSymbol, tickers []bookTicker, observed, received time.Time) *collection.PriceBook {
	usdt, usdc := map[string]collection.Quote{}, map[string]collection.Quote{}
	var usdtUSD, usdcUSD *collection.Quote
	active := make(map[string]spotSymbol)
	for _, symbol := range symbols {
		if symbol.Status != "TRADING" || !symbol.IsSpotTradingAllowed || symbol.BaseAsset == "" {
			continue
		}
		switch symbol.QuoteAsset {
		case "USD":
			if symbol.Symbol != "USDTUSD" && symbol.Symbol != "USDCUSD" {
				continue
			}
			if symbol.Symbol != symbol.BaseAsset+"USD" {
				continue
			}
		case "USDT", "USDC":
		default:
			continue
		}
		active[symbol.Symbol] = symbol
	}
	for _, ticker := range tickers {
		symbol, ok := active[ticker.Symbol]
		if !ok || !positiveQuantity(ticker.BidQty) || !positiveQuantity(ticker.AskQty) {
			continue
		}
		bid, bidErr := decimal.NewFromString(ticker.BidPrice)
		ask, askErr := decimal.NewFromString(ticker.AskPrice)
		if bidErr != nil || askErr != nil || !bid.IsPositive() || !ask.IsPositive() || bid.GreaterThan(ask) {
			continue
		}
		quote := collection.Quote{
			Price:      bid.Add(ask).Mul(decimal.New(5, -1)),
			Source:     "Binance.com Spot book midpoint",
			Path:       symbol.BaseAsset + "/" + symbol.QuoteAsset,
			PricedAt:   observed,
			ReceivedAt: received,
		}
		switch symbol.QuoteAsset {
		case "USDT":
			usdt[symbol.BaseAsset] = quote
		case "USDC":
			usdc[symbol.BaseAsset] = quote
		case "USD":
			if symbol.BaseAsset == "USDT" {
				usdtUSD = &quote
			} else {
				usdcUSD = &quote
			}
		}
	}
	return collection.FreezeStablePrices(usdt, usdc, usdtUSD, usdcUSD)
}

func positiveQuantity(raw string) bool {
	value, err := decimal.NewFromString(raw)
	return err == nil && value.IsPositive()
}

func getPublicPriceData(ctx context.Context, client *http.Client, endpoint string, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out); err != nil {
		return nil, fmt.Errorf("decode market data: %w", err)
	}
	return res.Header, nil
}
