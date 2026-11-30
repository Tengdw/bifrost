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
	"strconv"
	"strings"
	"sync"
	"time"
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
	if path == AssetBillsHistory {
		release, err := c.acquireBillsHistorySlot(ctx, keys)
		if err != nil {
			return err
		}
		defer release()
	} else if remaining := c.cooldown(keys); remaining > 0 {
		return rateLimited{delay: remaining}
	}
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

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("OKX read request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return c.throttle(keys, retryDelay(resp.Header.Get("Retry-After")))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	var envelope struct {
		Code string          `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err != nil || len(body) > maxResponse || json.Unmarshal(body, &envelope) != nil {
		if resp.StatusCode != http.StatusOK {
			return &APIError{StatusCode: resp.StatusCode}
		}
		return errors.New("invalid OKX response envelope")
	}
	if envelope.Code == "50011" || envelope.Code == "50040" {
		return c.throttle(keys, retryDelay(resp.Header.Get("Retry-After")))
	}
	if resp.StatusCode != http.StatusOK || envelope.Code != "0" {
		return &APIError{StatusCode: resp.StatusCode, Code: numericCode(envelope.Code)}
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 || data[0] != '[' || json.Unmarshal(data, out) != nil {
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

func retryDelay(header string) time.Duration {
	if seconds, err := strconv.Atoi(header); err == nil && seconds > 0 && seconds <= 86400 {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(header); err == nil {
		if delay := time.Until(date); delay > 0 {
			return delay
		}
	}
	return time.Minute
}
