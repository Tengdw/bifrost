package okx

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type precisionTransport func(*http.Request) (*http.Response, error)

func (f precisionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func publicResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestLoadDisplayPrecisionUsesOKXInstrumentRules(t *testing.T) {
	const spot = `{"code":"0","data":[
		{"instType":"SPOT","instId":"BTC-USDT","baseCcy":"BTC","quoteCcy":"USDT","state":"live","lotSz":"0.00001000","tickSz":"0.10"},
		{"instType":"SPOT","instId":"DUMMY-USDT","state":"test"}
	]}`
	const swap = `{"code":"0","data":[
		{"instType":"SWAP","instId":"BTC-USD-SWAP","instFamily":"BTC-USD","settleCcy":"BTC","state":"live","lotSz":"1","tickSz":"0.01"}
	]}`
	catalogs := map[string]string{"SPOT": spot, "SWAP": swap}
	client := &http.Client{Transport: precisionTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "openapi.okx.com" ||
			req.URL.Path != instrumentsPath || req.Header.Get("OK-ACCESS-KEY") != "" || req.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected public request: %v", req.URL)
		}
		return publicResponse(http.StatusOK, catalogs[req.URL.Query().Get("instType")]), nil
	})}
	for _, tc := range []struct {
		market, product, quote string
		quantity, price        int
	}{
		{"spot", "BTC-USDT", "USDT", 5, 1},
		{"swap", "BTC-USD-SWAP", "USD", 0, 2},
	} {
		t.Run(tc.market, func(t *testing.T) {
			rules, err := LoadDisplayPrecision(t.Context(), client, tc.market)
			rule := rules[tc.product]
			if err != nil || len(rules) != 1 || rule.Base != "BTC" || rule.Quote != tc.quote ||
				rule.QuantityDigits == nil || *rule.QuantityDigits != tc.quantity || rule.PriceDigits == nil || *rule.PriceDigits != tc.price {
				t.Fatalf("rules = %v, err = %v", rules, err)
			}
		})
	}
}

func TestLoadDisplayPrecisionPublishesWholeOptionMarket(t *testing.T) {
	for _, badFamily := range []bool{false, true} {
		t.Run(fmt.Sprint("invalid family: ", badFamily), func(t *testing.T) {
			client := &http.Client{Transport: precisionTransport(func(req *http.Request) (*http.Response, error) {
				q := req.URL.Query()
				if q.Get("instType") != "OPTION" {
					t.Fatalf("instrument type = %v", q)
				}
				switch req.URL.Path {
				case underlyingsPath:
					return publicResponse(http.StatusOK, `{"code":"0","data":[["BTC-USD","ETH-USD"]]}`), nil
				case instrumentsPath:
					family := q.Get("instFamily")
					if family != "BTC-USD" && family != "ETH-USD" {
						t.Fatalf("instrument family = %q", family)
					}
					coin, _, _ := strings.Cut(family, "-")
					if badFamily && coin == "ETH" {
						return publicResponse(http.StatusOK, `{"code":"0","data":null}`), nil
					}
					body := fmt.Sprintf(`{"code":"0","data":[{"instType":"OPTION","instId":"%s-270101-100-C","instFamily":"%s","settleCcy":"%s","state":"live","lotSz":"0.1","tickSz":"0.0001"}]}`, family, family, coin)
					return publicResponse(http.StatusOK, body), nil
				default:
					t.Fatalf("unexpected public path %s", req.URL.Path)
					return nil, nil
				}
			})}
			rules, err := LoadDisplayPrecision(t.Context(), client, "option")
			if badFamily {
				if rules != nil || err == nil {
					t.Fatalf("partial catalog published: %v, err = %v", rules, err)
				}
				return
			}
			btc := rules["BTC-USD-270101-100-C"]
			if err != nil || len(rules) != 2 || btc.Base != "BTC" || btc.Quote != "BTC" ||
				btc.PriceDigits == nil || *btc.PriceDigits != 4 {
				t.Fatalf("option rules = %v, err = %v", rules, err)
			}
		})
	}
}

func TestLoadDisplayPrecisionRejectsInvalidCatalogAndHonorsRateLimits(t *testing.T) {
	const prefix = `{"code":"0","data":[{"instType":"SPOT","instId":"BTC-USDT","baseCcy":"BTC","quoteCcy":"USDT","state":"live","lotSz":"1","tickSz":`
	for _, tc := range []struct {
		name, body string
		status     int
		throttled  bool
	}{
		{"invalid step", prefix + `"0"}]}`, 200, false},
		{"off-schema step", prefix + `"1e-8"}]}`, 200, false},
		{"trailing bytes", prefix + `"0.01"}]}bad`, 200, false},
		{"missing code", `{"data":[]}`, 200, false},
		{"empty market", `{"code":"0","data":[]}`, 200, false},
		{"OKX rate limit", `{"code":"50011","data":[]}`, 200, true},
		{"HTTP rate limit", "", 429, true},
		{"redirect", "", 302, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: precisionTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				res := publicResponse(tc.status, tc.body)
				res.Header.Set("Retry-After", "129600")
				res.Header.Set("Location", "https://example.invalid")
				return res, nil
			})}
			rules, err := LoadDisplayPrecision(t.Context(), client, "spot")
			if rules != nil || err == nil || requests != 1 {
				t.Fatalf("rules = %v, err = %v, requests = %d", rules, err, requests)
			}
			var retry interface{ RetryDelay() time.Duration }
			if errors.As(err, &retry) != tc.throttled || tc.throttled && retry.RetryDelay() != 36*time.Hour {
				t.Fatalf("unexpected throttle error: %v", err)
			}
		})
	}
}
