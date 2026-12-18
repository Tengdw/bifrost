package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	openapi "github.com/longbridge/openapi-go"
	"github.com/longbridge/openapi-go/config"
	lbhttp "github.com/longbridge/openapi-go/http"
	"github.com/longbridge/openapi-go/quote"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"github.com/shopspring/decimal"
)

var newYorkLocation = sync.OnceValues(func() (*time.Location, error) {
	return time.LoadLocation("America/New_York")
})

// Client 使用长桥 OpenAPI 查询美股交易日历和行情。
type Client struct {
	mu     sync.Mutex
	config *config.Config
	quotes *quoteAPI
}

type quoteAPI struct {
	*quote.QuoteContext
	http *lbhttp.Client
}

// NewClient 保存显式提供的凭据，首次查询时初始化 SDK。
func NewClient(appKey, appSecret, accessToken string) *Client {
	return &Client{config: &config.Config{
		AppKey:      appKey,
		AppSecret:   appSecret,
		AccessToken: accessToken,
	}}
}

// Close 释放空闲连接并关闭客户端。已发出的请求仍由各自的上下文控制。
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.quotes != nil {
		// 此客户端仅使用 HTTP，SDK 无 WebSocket 连接需要关闭。
		_ = c.quotes.Close()
		c.config.Client.CloseIdleConnections()
		c.quotes = nil
	}
	c.config = nil
}

func (c *Client) quoteContext(ctx context.Context) (*quoteAPI, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.config == nil {
		return nil, errors.New("longbridge client is closed")
	}
	if c.quotes != nil {
		return c.quotes, nil
	}
	if c.config.AppKey == "" || c.config.AppSecret == "" || c.config.AccessToken == "" {
		return nil, errors.New("longbridge requires app key, app secret and access token")
	}
	if c.config.Client == nil {
		c.config.Client = &http.Client{
			Transport: http.DefaultTransport.(*http.Transport).Clone(),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	sdkConfig := *c.config
	client := *c.config.Client
	client.Timeout = 0
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = managedQuoteTransport{next: base}
	sdkConfig.Client = &client
	httpClient, err := lbhttp.NewFromCfg(&sdkConfig)
	if err != nil {
		return nil, errors.New("initialize longbridge HTTP client")
	}
	quotes, err := quote.New(quote.WithHttpClient(httpClient), quote.WithTransport(quote.TransportHTTP), quote.WithEnableOvernight(true))
	if err != nil {
		return nil, errors.New("initialize longbridge quote SDK")
	}
	c.quotes = &quoteAPI{QuoteContext: quotes, http: httpClient}
	return c.quotes, nil
}

// TradingDays 查询 start 到 end（含）在纽约时区的美股交易日，值表示是否半日市。
func (c *Client) TradingDays(ctx context.Context, start, end time.Time) (map[string]bool, error) {
	loc, err := newYorkLocation()
	if err != nil {
		return nil, err
	}
	if start.IsZero() || end.IsZero() {
		return nil, errors.New("longbridge trading days require both dates")
	}
	start, end = midnight(start.In(loc)), midnight(end.In(loc))
	if end.Before(start) {
		return nil, errors.New("longbridge trading days: end date precedes start date")
	}
	quotes, err := c.quoteContext(ctx)
	if err != nil {
		return nil, err
	}

	result := make(map[string]bool)
	for begin := start; !begin.After(end); {
		// 单次查询最多一个月，按 28 个自然日分段以适应不同月份。
		last := begin.AddDate(0, 0, 27)
		if last.After(end) {
			last = end
		}
		days, err := marketRequest(ctx, "/quote/markets/trading-days", func(ctx context.Context) (*quote.MarketTradingDay, error) {
			return quotes.TradingDays(ctx, openapi.MarketUS, &begin, &last)
		})
		if err != nil {
			return nil, fmt.Errorf("longbridge trading days: %w", safeQuoteError(err))
		}
		// SDK 返回的日期用 UTC 承载日期字段，直接格式化可保留其交易日。
		for _, day := range days.TradeDay {
			result[day.Format(time.DateOnly)] = false
		}
		for _, day := range days.HalfTradeDay {
			result[day.Format(time.DateOnly)] = true
		}
		begin = last.AddDate(0, 0, 1)
	}
	firstDate, lastDate := start.Format(time.DateOnly), end.Format(time.DateOnly)
	for day := range result {
		if day < firstDate || day > lastDate {
			return nil, errors.New("longbridge trading days: response date outside the requested range")
		}
	}
	return result, nil
}

// DailyClose 查询 day 在纽约时区对应日期的不复权常规时段日 K 收盘价。空日 K 返回零且无错误。
func (c *Client) DailyClose(ctx context.Context, symbol string, day time.Time) (decimal.Decimal, error) {
	loc, err := newYorkLocation()
	if err != nil {
		return decimal.Zero, err
	}
	if day.IsZero() || len(symbol) <= len(".US") || !strings.HasSuffix(symbol, ".US") {
		return decimal.Zero, errors.New("longbridge daily close requires a date and a .US symbol")
	}
	day = midnight(day.In(loc))
	bars, err := c.historyCandles(ctx, symbol, day, "DAY")
	if err != nil {
		return decimal.Zero, fmt.Errorf("longbridge daily close: %w", err)
	}
	if len(bars) == 0 {
		return decimal.Zero, nil
	}
	if len(bars) != 1 {
		return decimal.Zero, fmt.Errorf("longbridge daily close: expected one candle for %s", day.Format(time.DateOnly))
	}
	var bar marketRow
	if err := json.Unmarshal(bars[0], &bar); err != nil {
		return decimal.Zero, fmt.Errorf("%w: invalid daily candle", collection.ErrEquitySessionUnverified)
	}
	if !bar.Session.matches(quotev1.TradeSession_NORMAL_TRADE, true) {
		return decimal.Zero, fmt.Errorf("%w: non-regular daily candle", collection.ErrEquitySessionUnverified)
	}
	// 官方美股日 K 的 Unix 秒时间戳对应纽约当日零点，随夏令时变化。
	unix, err := bar.Timestamp.Int64()
	if err != nil || unix != day.Unix() {
		return decimal.Zero, fmt.Errorf("longbridge daily close: unexpected candle timestamp for %s", day.Format(time.DateOnly))
	}
	price, err := decimal.NewFromString(bar.Close.String())
	if err != nil || !price.IsPositive() {
		return decimal.Zero, errors.New("longbridge daily close: missing or non-positive close")
	}
	return price, nil
}

func safeQuoteError(err error) error {
	// SDK 错误可含原始响应，调用方只记录稳定的错误码和取消状态。
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	var requestFailure *holdingrequest.Failure
	if errors.As(err, &requestFailure) {
		return requestFailure
	}
	var apiErr *lbhttp.ApiError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.HttpStatus == http.StatusRequestTimeout:
			return &holdingrequest.Failure{Code: holdingrequest.Timeout}
		case apiErr.HttpStatus == http.StatusUnauthorized || apiErr.HttpStatus == http.StatusForbidden || apiErr.Code == 301604:
			return fmt.Errorf("HTTP %d (code %d): %w", apiErr.HttpStatus, apiErr.Code, &holdingrequest.Failure{Code: holdingrequest.PermissionDenied})
		}
		return fmt.Errorf("HTTP %d (code %d)", apiErr.HttpStatus, apiErr.Code)
	}
	return errors.New("quote request or response decoding failed")
}
