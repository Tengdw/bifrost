package okxapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"bifrost/internal/holdingrequest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGetSignsQueryAndUsesCredentialRegion(t *testing.T) {
	for _, tc := range []struct{ region, host string }{
		{"", "openapi.okx.com"}, {"global", "openapi.okx.com"}, {"us", "us.okx.com"}, {"eu", "eea.okx.com"},
	} {
		t.Run(tc.region, func(t *testing.T) {
			credentials := Credentials{APIKey: "fixture-key", SecretKey: "fixture-signing-key", Passphrase: "fixture-passphrase", Region: tc.region}
			client := NewClient("", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				const uri = "/api/v5/account/balance?ccy=BTC%2CETH&filter=a+b"
				if req.URL.Scheme != "https" || req.URL.Host != tc.host || req.URL.RequestURI() != uri || req.Method != http.MethodGet || req.Body != nil {
					t.Fatal("unexpected signed request destination")
				}
				timestamp := req.Header.Get("OK-ACCESS-TIMESTAMP")
				if _, err := time.Parse("2006-01-02T15:04:05.000Z", timestamp); err != nil {
					t.Fatal("invalid request timestamp", err)
				}
				mac := hmac.New(sha256.New, []byte(credentials.SecretKey))
				_, _ = fmt.Fprint(mac, timestamp+"GET"+uri)
				if req.Header.Get("OK-ACCESS-SIGN") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) ||
					req.Header.Get("OK-ACCESS-KEY") != credentials.APIKey || req.Header.Get("OK-ACCESS-PASSPHRASE") != credentials.Passphrase {
					t.Fatal("request authentication differs from OKX signature contract")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[{"ccy":"BTC"}]}`))}, nil
			})})
			var out []struct{ Ccy string }
			err := client.Get(context.Background(), credentials, "/api/v5/account/balance", url.Values{"filter": {"a b"}, "ccy": {"BTC,ETH"}}, &out)
			if err != nil || len(out) != 1 || out[0].Ccy != "BTC" {
				t.Fatal("failed to decode OKX data array", err)
			}
		})
	}
}

func TestGetRejectsOtherDestinations(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "openapi.okx.com" || req.URL.Path != AccountConfig {
			t.Fatal("unexpected outbound request destination")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.example/"}}, Body: http.NoBody}, nil
	})}
	ctx := context.Background()
	var out []any
	if err := NewClient("https://other.example", client).Get(ctx, Credentials{}, AccountConfig, nil, &out); err == nil {
		t.Fatal("accepted an unsupported host")
	}
	api := NewClient("", client)
	if err := api.Get(ctx, Credentials{Region: "https://other.example"}, AccountConfig, nil, &out); err == nil {
		t.Fatal("accepted an unsupported region")
	}
	if err := api.Get(ctx, Credentials{}, "/api/v5/trade/order", nil, &out); err == nil {
		t.Fatal("accepted an unsupported endpoint")
	}
	if err := api.Get(ctx, Credentials{}, "/api/v5/asset/bills", nil, &out); err == nil {
		t.Fatal("accepted the short-history endpoint")
	}
	if err := api.Get(ctx, Credentials{}, AccountConfig, nil, &out); err == nil {
		t.Fatal("treated redirect as success")
	}
}

func TestGetRejectsMalformedResponsesAndReportsThrottling(t *testing.T) {
	for _, tc := range []struct {
		body      string
		status    int
		throttled bool
	}{
		{`{"code":"0"}`, 200, false},
		{`{"code":"0","data":null}`, 200, false},
		{`{"code":"00000","data":[],"msg":"fixture-sensitive-message"}`, 200, false},
		{`{"code":"50011","data":[]}`, 200, true},
		{``, 429, true},
	} {
		client := NewClient("", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {"7"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})})
		var out []any
		err := client.Get(context.Background(), Credentials{}, AccountConfig, nil, &out)
		if err == nil || strings.Contains(err.Error(), "fixture-sensitive-message") {
			t.Fatal("unexpected response handling", tc.status)
		}
		var throttle interface{ RetryDelay() time.Duration }
		if errors.As(err, &throttle) != tc.throttled || tc.throttled && throttle.RetryDelay() != 7*time.Second {
			t.Fatal("unexpected throttle classification", err)
		}
	}
}

func TestGetCachesCooldownByDomainAccountAndEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"HTTP 429", "", 429},
		{"OKX 50011", `{"code":"50011","data":[]}`, 200},
		{"OKX 50040", `{"code":"50040","data":[]}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			client := NewClient("", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {"7"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[]}`))}, nil
			})})
			ctx := context.Background()
			var out []any
			first := Credentials{Region: "eu", APIKey: "fixture-first", AccountID: "account-a"}
			if err := client.Get(ctx, first, AccountConfig, nil, &out); err == nil {
				t.Fatal("expected throttle decision")
			}
			for _, blocked := range []Credentials{
				first,
				{Region: "eu", APIKey: "fixture-first"},
				{Region: "eu", APIKey: "fixture-rotated", AccountID: "account-a"},
			} {
				var throttle interface{ RetryDelay() time.Duration }
				err := client.Get(ctx, blocked, AccountConfig, url.Values{"query": {"changed"}}, &out)
				if !errors.As(err, &throttle) || throttle.RetryDelay() <= 0 || throttle.RetryDelay() > 7*time.Second || requests != 1 {
					t.Fatal("repeated request ignored cached cooldown", err)
				}
			}
			if err := client.Get(ctx, first, "/api/v5/asset/balances", nil, &out); err != nil {
				t.Fatal("unrelated endpoint blocked", err)
			}
			if err := client.Get(ctx, Credentials{Region: "us", APIKey: first.APIKey, AccountID: first.AccountID}, AccountConfig, nil, &out); err != nil {
				t.Fatal("unrelated region blocked", err)
			}
			if err := client.Get(ctx, Credentials{Region: "eu", APIKey: "fixture-unrelated", AccountID: "account-b"}, AccountConfig, nil, &out); err != nil {
				t.Fatal("unrelated account blocked", err)
			}
			for key := range client.cooldowns {
				client.cooldowns[key] = time.Now().Add(-time.Second)
			}
			if err := client.Get(ctx, first, AccountConfig, nil, &out); err != nil || requests != 5 {
				t.Fatal("request did not resume after cooldown", err)
			}
		})
	}
}

func TestAccountConfigSharesCooldownBetweenVerificationAndHoldings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"HTTP 429", "", http.StatusTooManyRequests},
		{"OKX 50011", `{"code":"50011","data":[]}`, http.StatusOK},
		{"OKX 50040", `{"code":"50040","data":[]}`, http.StatusBadRequest},
	} {
		for _, first := range []string{"verification", "holdings"} {
			t.Run(tc.name+"/"+first, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					const delay = 7 * time.Second
					start := time.Now()
					var requests atomic.Int32
					client := NewClient("", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
						if requests.Add(1) == 1 {
							return &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": {"7"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
						}
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[{"uid":"42","perm":"read_only"}]}`))}, nil
					})})
					unbound := Credentials{APIKey: "test-key"}
					bound := unbound
					bound.AccountID = "account-a"
					verify := func() error {
						_, err := ReadOnlyAccountConfig(t.Context(), client, unbound)
						return err
					}
					assertThrottled := func(err error) {
						t.Helper()
						var throttle interface{ RetryDelay() time.Duration }
						if calls := requests.Load(); !errors.As(err, &throttle) || throttle.RetryDelay() != delay || calls != 1 {
							t.Fatalf("verification throttle = %v after %d requests", err, calls)
						}
					}
					if first == "verification" {
						assertThrottled(verify())
					}
					gate, slots := holdingrequest.NewGate(nil), make(chan struct{}, 1)
					root, cancel := context.WithTimeout(t.Context(), 15*time.Second)
					defer cancel()
					var latest atomic.Pointer[holdingrequest.Progress]
					ctx, wallet := holdingrequest.WithWallet(root, gate, slots, func(p holdingrequest.Progress) { latest.Store(&p) })
					done := make(chan error, 1)
					go func() {
						_, err := ReadOnlyAccountConfig(ctx, client, bound)
						done <- err
					}()
					synctest.Wait()
					progress := latest.Load()
					if progress.RequestPhase == nil || *progress.RequestPhase != holdingrequest.Waiting ||
						progress.NextRetryAt == nil || !progress.NextRetryAt.Equal(start.Add(delay)) || len(slots) != 0 || requests.Load() != 1 {
						t.Fatalf("holdings did not wait outside the slot: progress=%+v slots=%d requests=%d", progress, len(slots), requests.Load())
					}
					assertThrottled(verify())
					if err := <-done; err != nil || requests.Load() != 2 || time.Since(start) != delay {
						t.Fatalf("holdings resumed after %v with %d requests: %v", time.Since(start), requests.Load(), err)
					}
					wantRetries := 0
					if first == "holdings" {
						wantRetries = 1
					}
					if retries := wallet.Finish(nil).RetryCount; retries != wantRetries {
						t.Fatalf("holdings retries = %d, want %d", retries, wantRetries)
					}
				})
			})
		}
	}
}

func TestHoldingsRechecksOKXCooldownAfterQueueing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requests atomic.Int32
		client := NewClient("", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			if requests.Add(1) == 1 {
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"2"}}, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[]}`))}, nil
		})})
		credentials := Credentials{APIKey: "test-key"}
		get := func(ctx context.Context, path string) error {
			var out []any
			return client.Get(ctx, credentials, path, nil, &out)
		}
		gate, slots := holdingrequest.NewGate(nil), make(chan struct{}, 1)
		slots <- struct{}{}
		root, cancel := context.WithCancel(t.Context())
		defer cancel()
		var latest atomic.Pointer[holdingrequest.Progress]
		ctx, wallet := holdingrequest.WithWallet(root, gate, slots, func(p holdingrequest.Progress) { latest.Store(&p) })
		done := make(chan error, 1)
		go func() { done <- get(ctx, AccountConfig) }()
		synctest.Wait()
		if progress := latest.Load(); requests.Load() != 0 || progress.RequestPhase == nil || *progress.RequestPhase != holdingrequest.Queued {
			t.Fatalf("holdings bypassed the full request slots: progress=%+v requests=%d", progress, requests.Load())
		}
		var throttle interface{ RetryDelay() time.Duration }
		if err := get(t.Context(), AccountConfig); !errors.As(err, &throttle) {
			t.Fatalf("expected verification to record a cooldown: %v", err)
		}
		<-slots
		synctest.Wait()
		if progress := latest.Load(); requests.Load() != 1 || progress.RequestPhase == nil || *progress.RequestPhase != holdingrequest.Waiting || len(slots) != 0 {
			t.Fatalf("queued holdings ignored cooldown or held its slot: progress=%+v slots=%d requests=%d", progress, len(slots), requests.Load())
		}
		other, _ := holdingrequest.WithWallet(t.Context(), gate, slots, nil)
		if err := get(other, "/api/v5/asset/balances"); err != nil || !time.Now().Equal(start) {
			t.Fatalf("independent endpoint waited behind account config cooldown: %v", err)
		}
		if err := <-done; err != nil || requests.Load() != 3 || wallet.Finish(err).RetryCount != 0 {
			t.Fatalf("queued holdings did not resume as a first attempt: requests=%d error=%v", requests.Load(), err)
		}
	})
}

func TestHoldingsOKXTransportAndJSONFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     func() io.ReadCloser
		err      error
		wantCode string
		retries  int
	}{
		{name: "connection reset", err: syscall.ECONNRESET, wantCode: holdingrequest.ConnectionInterrupted, retries: 2},
		{name: "truncated response", body: func() io.ReadCloser { return io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF)) }, wantCode: holdingrequest.ConnectionInterrupted, retries: 2},
		{name: "complete malformed JSON", body: func() io.ReadCloser { return io.NopCloser(strings.NewReader(`{"code":"0","data":[`)) }, wantCode: holdingrequest.InvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				client := NewClient("", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					if tc.err != nil {
						return nil, tc.err
					}
					return &http.Response{StatusCode: http.StatusOK, Body: tc.body()}, nil
				})})
				ctx, wallet := holdingrequest.WithWallet(t.Context(), holdingrequest.NewGate(nil), make(chan struct{}, 1), nil)
				var out []any
				err := client.Get(ctx, Credentials{}, AccountConfig, nil, &out)
				if code := holdingrequest.Classified(err).Code; code != tc.wantCode || calls != 1+tc.retries || wallet.Finish(err).RetryCount != tc.retries {
					t.Fatalf("code=%s calls=%d error=%v, want %s and %d calls", code, calls, err, tc.wantCode, 1+tc.retries)
				}
			})
		})
	}
}

func TestAssetBillsHistorySpacedAfterResponseForSameAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		firstStarted := make(chan struct{})
		firstFinished := make(chan struct{})
		start := time.Now()
		client := NewClient("", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != AssetBillsHistory || req.URL.Query().Get("pagingType") != "2" {
				t.Error("unexpected history request destination or pagination mode")
			}
			switch req.Header.Get("OK-ACCESS-KEY") {
			case "first-key":
				close(firstStarted)
				time.Sleep(400 * time.Millisecond)
			case "rotated-key":
				if elapsed := time.Since(start); elapsed < 1500*time.Millisecond {
					t.Errorf("next request started %v after first request started", elapsed)
				}
			case "other-key":
				if time.Since(start) != 0 {
					t.Error("independent account was delayed")
				}
			default:
				t.Error("canceled request reached the transport")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[]}`))}, nil
		})})
		get := func(ctx context.Context, apiKey, account, billType string) error {
			var out []any
			return client.Get(ctx, Credentials{APIKey: apiKey, AccountID: account}, AssetBillsHistory,
				url.Values{"type": {billType}, "pagingType": {"2"}}, &out)
		}
		go func() {
			defer close(firstFinished)
			if err := get(t.Context(), "first-key", "account-a", "339"); err != nil {
				t.Error(err)
			}
		}()
		<-firstStarted
		if err := get(t.Context(), "other-key", "account-b", "339"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		if err := get(ctx, "canceled-key", "account-a", "340"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting request did not respect its deadline: %v", err)
		}
		if err := get(t.Context(), "rotated-key", "account-a", "341"); err != nil {
			t.Fatal(err)
		}
		<-firstFinished
	})
}
