// Package okxapi signs requests to OKX's read-only asset endpoints.
package okxapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"bifrost/internal/holdingrequest"
)

const (
	DefaultBaseURL = "https://openapi.okx.com"
	USBaseURL      = "https://us.okx.com"
	EUBaseURL      = "https://eea.okx.com"
	RegionGlobal   = "global"
	RegionUS       = "us"
	RegionEU       = "eu"

	AccountConfig     = "/api/v5/account/config"
	AssetBillsHistory = "/api/v5/asset/bills-history"
	maxResponse       = 16 << 20
)

type Credentials struct {
	APIKey     string
	SecretKey  string
	Passphrase string
	Region     string
	AccountID  string // optional until the account is bound
}

type Client struct {
	baseURL      string
	http         *http.Client
	mu           sync.Mutex
	cooldowns    map[cooldownKey]time.Time
	billRequests map[cooldownKey]*billHistoryRequest
}

func NewClient(baseURL string, client *http.Client) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURL = strings.TrimSuffix(baseURL, "/")
	if client == nil {
		client = http.DefaultClient
	}
	copyClient := *client
	if copyClient.Timeout <= 0 {
		copyClient.Timeout = 15 * time.Second
	}
	copyClient.Jar = nil
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{baseURL: baseURL, http: &copyClient, cooldowns: make(map[cooldownKey]time.Time)}
}

func (c *Client) domain(region string) (string, error) {
	baseURL := c.baseURL
	switch region {
	case "":
	case RegionGlobal:
		baseURL = DefaultBaseURL
	case RegionUS:
		baseURL = USBaseURL
	case RegionEU:
		baseURL = EUBaseURL
	default:
		return "", errors.New("unsupported OKX API region")
	}
	switch baseURL {
	case DefaultBaseURL, USBaseURL, EUBaseURL:
		return baseURL, nil
	default:
		return "", errors.New("unsupported OKX API domain")
	}
}

// Get decodes the data array from a successful OKX V5 response.
func (c *Client) Get(ctx context.Context, credentials Credentials, path string, query url.Values, out any) error {
	domain, err := c.domain(credentials.Region)
	if err != nil {
		return err
	}
	switch path {
	case AccountConfig, "/api/v5/asset/balances", "/api/v5/account/balance", "/api/v5/account/positions",
		"/api/v5/finance/savings/balance", AssetBillsHistory, "/api/v5/asset/asset-valuation":
	default:
		return errors.New("unsupported OKX read endpoint")
	}
	keys := cooldownKeys(domain, path, credentials)
	if holdingrequest.Active(ctx) {
		var prepare func(context.Context) (func(bool), error)
		if path == AssetBillsHistory {
			prepare = func(ctx context.Context) (func(bool), error) {
				return c.acquireBillsHistorySlot(ctx, keys, true)
			}
		}
		account := credentials.AccountID
		if account == "" {
			account = fmt.Sprintf("%x", keys[0].keyHash)
		}
		ctx = holdingrequest.WithEndpoint(ctx, path, account)
		ctx = holdingrequest.WithQuotas(ctx, holdingrequest.Quota{
			Key: "uid:" + path + ":" + account, Window: 2 * time.Second, Limit: 10, Reserved: 4, Cost: 1,
		})
		scope := holdingrequest.OKXScope(strings.TrimPrefix(domain, "https://"))
		cooldown := func() time.Time { return c.cooldownUntil(keys) }
		return holdingrequest.DoWithCooldown(ctx, scope, cooldown, prepare, func(ctx context.Context) error {
			return c.get(ctx, credentials, domain, path, query, out, keys)
		})
	}
	if path == AssetBillsHistory {
		release, err := c.acquireBillsHistorySlot(ctx, keys, false)
		if err != nil {
			return err
		}
		defer release(true)
	} else if remaining := time.Until(c.cooldownUntil(keys)); remaining > 0 {
		return rateLimited{delay: remaining}
	}
	return c.get(ctx, credentials, domain, path, query, out, keys)
}

func (c *Client) get(ctx context.Context, credentials Credentials, domain, path string, query url.Values, out any, keys []cooldownKey) error {
	managed := holdingrequest.Active(ctx)
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, domain+path, nil)
	if err != nil {
		return errors.New("invalid OKX read request")
	}
	timestamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	mac := hmac.New(sha256.New, []byte(credentials.SecretKey))
	_, _ = mac.Write([]byte(timestamp + req.Method + req.URL.RequestURI()))
	req.Header.Set("OK-ACCESS-KEY", credentials.APIKey)
	req.Header.Set("OK-ACCESS-SIGN", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	req.Header.Set("OK-ACCESS-TIMESTAMP", timestamp)
	req.Header.Set("OK-ACCESS-PASSPHRASE", credentials.Passphrase)
	req.Header.Set("Accept", "application/json")

	resp, err := holdingrequest.HTTPClient(ctx, c.http).Do(req)
	if err != nil {
		if managed {
			return holdingrequest.TransportFailure(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("OKX read request failed")
	}
	defer resp.Body.Close()
	retryAfter := resp.Header.Get("Retry-After")
	if resp.StatusCode == http.StatusTooManyRequests {
		return c.throttle(keys, retryAfter, managed)
	}
	if managed && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
		return holdingrequest.HTTPFailure(resp.StatusCode, retryAfter, time.Now())
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	var envelope struct {
		Code string          `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err != nil || len(body) > maxResponse || json.Unmarshal(body, &envelope) != nil {
		if managed {
			if err != nil {
				return holdingrequest.TransportFailure(err)
			}
			return holdingrequest.DecodeFailure(err)
		}
		if resp.StatusCode != http.StatusOK {
			return &APIError{StatusCode: resp.StatusCode}
		}
		return errors.New("invalid OKX response envelope")
	}
	if envelope.Code == "50011" || envelope.Code == "50040" {
		return c.throttle(keys, retryAfter, managed)
	}
	if resp.StatusCode != http.StatusOK || envelope.Code != "0" {
		if managed {
			switch envelope.Code {
			case "50004":
				return holdingrequest.HTTPFailure(http.StatusRequestTimeout, retryAfter, time.Now())
			case "50007", "50100", "50119", "50120", "50121":
				return &holdingrequest.Failure{Code: holdingrequest.PermissionDenied}
			}
			if envelope.Code == "" {
				return &holdingrequest.Failure{Code: holdingrequest.InvalidResponse}
			}
			return &holdingrequest.Failure{Code: holdingrequest.RequestFailed}
		}
		return &APIError{StatusCode: resp.StatusCode, Code: numericCode(envelope.Code)}
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || data[0] != '[' || json.Unmarshal(data, out) != nil {
		if managed {
			return &holdingrequest.Failure{Code: holdingrequest.InvalidResponse}
		}
		return errors.New("invalid OKX response data")
	}
	return nil
}

// APIError retains only the status and error code safe for reporting.
type APIError struct {
	StatusCode int
	Code       string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("OKX read failed (HTTP %d, code %s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("OKX read failed (HTTP %d)", e.StatusCode)
}

func numericCode(code string) string {
	if len(code) != 5 {
		return ""
	}
	for _, ch := range code {
		if ch < '0' || ch > '9' {
			return ""
		}
	}
	return code
}

type rateLimited struct{ delay time.Duration }

func (e rateLimited) Error() string             { return "OKX read rate limited" }
func (e rateLimited) RetryDelay() time.Duration { return e.delay }
