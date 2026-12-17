// Package exchange limits outbound traffic to the supported read-only endpoints.
package exchange

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/accounts"
	"bifrost/internal/holdingrequest"
)

type Reader struct {
	Credentials  accounts.Credentials
	HTTP         *http.Client
	offsetMillis int64
	clockReady   bool
}

var endpoints = map[string]string{
	"/api/v3/account":                         "GET",
	"/sapi/v1/asset/get-funding-asset":        "POST",
	"/sapi/v1/asset/wallet/balance":           "GET",
	"/sapi/v1/equity/market/exchangeInfo":     "GET",
	"/sapi/v1/equity/market/quote":            "GET",
	"/sapi/v1/equity/market/tokenized-assets": "GET",
	"/sapi/v1/simple-earn/flexible/position":  "GET",
	"/sapi/v1/simple-earn/locked/position":    "GET",
	"/fapi/v1/accountConfig":                  "GET",
	"/fapi/v3/account":                        "GET",
	"/fapi/v3/positionRisk":                   "GET",
	"/api/v3/exchangeInfo":                    "GET",
	"/api/v3/openOrders":                      "GET",
	"/api/v3/order":                           "GET",
	"/api/v3/allOrders":                       "GET",
	"/api/v3/myTrades":                        "GET",
	"/fapi/v1/openOrders":                     "GET",
	"/fapi/v1/order":                          "GET",
	"/fapi/v1/allOrders":                      "GET",
	"/fapi/v1/userTrades":                     "GET",
	"/fapi/v1/income":                         "GET",
	"/api/v3/myAllocations":                   "GET",
}

type rateLimited struct {
	status int
	delay  time.Duration
}

func (e rateLimited) Error() string             { return fmt.Sprintf("exchange read failed (HTTP %d)", e.status) }
func (e rateLimited) RetryDelay() time.Duration { return e.delay }

func throttleError(res *http.Response) error {
	delay := time.Minute
	if res.StatusCode == http.StatusTeapot {
		delay = 5 * time.Minute
	}
	header := res.Header.Get("Retry-After")
	if seconds, err := strconv.Atoi(header); err == nil && seconds > 0 && seconds <= 86400 {
		delay = time.Duration(seconds) * time.Second
	} else if retryAt, err := http.ParseTime(header); err == nil && time.Until(retryAt) > 0 {
		delay = time.Until(retryAt)
	}
	return rateLimited{status: res.StatusCode, delay: delay}
}

func Client() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// 每个 Reader 只属于一次钱包采集，按交易所时钟校准签名，不记录签名请求。
func (r *Reader) calibrate(ctx context.Context, futures bool) error {
	if r.clockReady {
		return nil
	}
	addr := "https://api.binance.com/api/v3/time"
	if futures {
		addr = "https://fapi.binance.com/fapi/v1/time"
	}
	ctx = holdingrequest.WithOperation(ctx, holdingrequest.BinanceClock, 0)
	path := "/api/v3/time"
	if futures {
		path = "/fapi/v1/time"
	}
	ctx = binanceMarketRequest(ctx, path)
	return holdingrequest.Do(ctx, holdingrequest.BinanceScope, holdingrequest.BinanceScope, nil, func(ctx context.Context) error {
		return r.readClock(ctx, addr)
	})
}

func (r *Reader) readClock(ctx context.Context, addr string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return errors.New("invalid clock request")
	}
	before := time.Now()
	res, err := holdingrequest.HTTPClient(ctx, r.HTTP).Do(req)
	if err != nil {
		return holdingrequest.TransportFailure(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return exchangeFailure(ctx, res)
	}
	var clock struct{ ServerTime int64 }
	if err := readJSON(res.Body, 2048, &clock); err != nil {
		return holdingrequest.TransportFailure(err)
	}
	if clock.ServerTime <= 0 {
		return &holdingrequest.Failure{Code: holdingrequest.InvalidResponse}
	}
	r.offsetMillis = before.Add(time.Since(before)/2).UnixMilli() - clock.ServerTime
	r.clockReady = true
	return nil
}

func (r *Reader) Do(ctx context.Context, method, path string, args url.Values, out any) error {
	if endpoints[path] != method || method == "" {
		return errors.New("unsupported read endpoint")
	}
	keyOnly := strings.HasPrefix(path, "/sapi/v1/equity/market/")
	public := path == "/api/v3/exchangeInfo"
	if !keyOnly && !public {
		if err := r.calibrate(ctx, strings.HasPrefix(path, "/fapi/")); err != nil {
			return err
		}
	}
	ctx = binanceOperation(ctx, path, args)
	ctx = binanceMarketRequest(ctx, path)
	if !public {
		ctx = holdingrequest.WithPrivateEndpoint(ctx, path)
	}
	if strings.HasPrefix(path, "/sapi/") {
		// SAPI 的请求也纳入进程内保守 IP 和 UID 预算；服务端退避仍优先。
		ctx = holdingrequest.WithQuotas(ctx,
			holdingrequest.Quota{Key: "sapi-ip", Window: time.Minute, Limit: 1200, Reserved: 400, Cost: 150},
			holdingrequest.AccountQuota(ctx, holdingrequest.Quota{Key: "sapi-uid", Window: time.Minute, Limit: 1200, Reserved: 400, Cost: 150}),
		)
	}
	return holdingrequest.Do(ctx, holdingrequest.BinanceScope, holdingrequest.BinanceScope, nil, func(ctx context.Context) error {
		return r.read(ctx, method, path, args, out, keyOnly, public)
	})
}

func binanceOperation(ctx context.Context, path string, args url.Values) context.Context {
	var stage holdingrequest.Stage
	var page int
	switch path {
	case "/api/v3/account":
		stage = holdingrequest.SpotBalance
	case "/sapi/v1/asset/get-funding-asset":
		stage = holdingrequest.FundingBalance
	case "/sapi/v1/asset/wallet/balance":
		stage = holdingrequest.FundingWallet
	case "/sapi/v1/equity/market/tokenized-assets":
		stage = holdingrequest.BStocksDirectory
	case "/sapi/v1/equity/market/exchangeInfo":
		stage = holdingrequest.EquityDirectory
	case "/sapi/v1/equity/market/quote":
		stage = holdingrequest.EquityQuote
	case "/sapi/v1/simple-earn/flexible/position":
		stage = holdingrequest.EarnFlexible
		page, _ = strconv.Atoi(args.Get("current"))
	case "/sapi/v1/simple-earn/locked/position":
		stage = holdingrequest.EarnLocked
		page, _ = strconv.Atoi(args.Get("current"))
	case "/fapi/v1/accountConfig":
		stage = holdingrequest.FuturesConfig
	case "/fapi/v3/account":
		stage = holdingrequest.FuturesBalance
	case "/fapi/v3/positionRisk":
		stage = holdingrequest.FuturesPositions
	}
	return holdingrequest.WithDefaultOperation(ctx, stage, page)
}

func (r *Reader) read(ctx context.Context, method, path string, args url.Values, out any, keyOnly, public bool) error {
	base := "https://api.binance.com"
	if strings.HasPrefix(path, "/fapi/") {
		base = "https://fapi.binance.com"
	}
	q := url.Values{}
	for k, vs := range args {
		for _, v := range vs {
			q.Add(k, v)
		}
	}

	if !keyOnly && !public {
		q.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli()-r.offsetMillis, 10))
		q.Set("recvWindow", "5000")
	}
	query := q.Encode()
	if !keyOnly && !public {
		mac := hmac.New(sha256.New, []byte(r.Credentials.APISecret))
		mac.Write([]byte(query))
		query += "&signature=" + hex.EncodeToString(mac.Sum(nil))
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path+"?"+query, nil)
	if err != nil {
		return errors.New("invalid read request")
	}
	if !public {
		req.Header.Set("X-MBX-APIKEY", r.Credentials.APIKey)
	}
	res, err := holdingrequest.HTTPClient(ctx, r.HTTP).Do(req)
	if err != nil {
		return holdingrequest.TransportFailure(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return exchangeFailure(ctx, res)
	}
	return readJSON(res.Body, 16<<20, out)
}

func readJSON(reader io.Reader, limit int64, out any) error {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return holdingrequest.TransportFailure(err)
	}
	if int64(len(body)) > limit || json.Unmarshal(body, out) != nil {
		return &holdingrequest.Failure{Code: holdingrequest.InvalidResponse}
	}
	return nil
}

func exchangeFailure(ctx context.Context, res *http.Response) error {
	if holdingrequest.Active(ctx) {
		return holdingrequest.HTTPFailure(res.StatusCode, res.Header.Get("Retry-After"), time.Now())
	}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusTeapot {
		return throttleError(res)
	}
	return fmt.Errorf("exchange read failed (HTTP %d)", res.StatusCode)
}
