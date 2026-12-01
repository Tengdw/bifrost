package main

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/accounts"
	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/okxapi"
)

type holdingsRetryTransport func(*http.Request) (*http.Response, error)

func (f holdingsRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func holdingsReply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestBinanceCollectorRetriesOnlyFailedPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		ctx, wallet := holdingrequest.WithWallet(ctx, holdingrequest.NewGate(nil), make(chan struct{}, 1), nil)
		var calls []string
		var firstTimestamp string
		client := &http.Client{Transport: holdingsRetryTransport(func(req *http.Request) (*http.Response, error) {
			query := req.URL.Query()
			page := query.Get("current")
			calls = append(calls, req.URL.Path+":"+page)
			switch req.URL.Path {
			case "/api/v3/time":
				return holdingsReply(200, `{"serverTime":1735689600000}`)
			case "/sapi/v1/simple-earn/flexible/position":
				if page == "1" {
					return holdingsReply(200, `{"total":2,"rows":[{"productId":"one","asset":"USD","totalAmount":"1"}]}`)
				}
				if page == "2" && firstTimestamp == "" {
					firstTimestamp = query.Get("timestamp")
					return holdingsReply(503, "")
				}
				if page != "2" || firstTimestamp == query.Get("timestamp") || query.Get("signature") == "" {
					t.Fatal("retry did not sign the original page with a fresh timestamp")
				}
				return holdingsReply(200, `{"total":2,"rows":[{"productId":"two","asset":"USD","totalAmount":"2"}]}`)
			case "/sapi/v1/simple-earn/locked/position":
				return holdingsReply(200, `{"total":0,"rows":[]}`)
			default:
				t.Fatalf("unexpected endpoint %s", req.URL.Path)
				return nil, nil
			}
		})}
		result, err := binanceInstitution(client, false, nil, nil).collect(ctx, "account", "earn", accounts.Credentials{APISecret: "synthetic"}, nil)
		expected := []string{"/api/v3/time:", "/sapi/v1/simple-earn/flexible/position:1", "/sapi/v1/simple-earn/flexible/position:2",
			"/sapi/v1/simple-earn/flexible/position:2", "/sapi/v1/simple-earn/locked/position:1"}
		final := wallet.Finish(err)
		if err != nil || !result.Complete || len(result.Items) != 2 || final.RetryCount != 1 ||
			final.RetryStage == nil || *final.RetryStage != holdingrequest.EarnFlexible || final.RetryPage == nil || *final.RetryPage != 2 ||
			!reflect.DeepEqual(calls, expected) {
			t.Fatalf("retry replayed wallet or lost holdings: calls=%v items=%v complete=%t progress=%+v err=%v", calls, result.Items, result.Complete, final, err)
		}
	})
}

func TestOKXCollectorRetriesOnlyFailedBillsCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		ctx, wallet := holdingrequest.WithWallet(ctx, holdingrequest.NewGate(nil), make(chan struct{}, 1), nil)
		var calls []string
		cursorCalls := 0
		client := &http.Client{Transport: holdingsRetryTransport(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case okxapi.AccountConfig:
				calls = append(calls, "config")
				return holdingsReply(200, `{"code":"0","data":[{"perm":"read_only"}]}`)
			case "/api/v5/finance/savings/balance":
				calls = append(calls, "savings")
				return holdingsReply(200, `{"code":"0","data":[]}`)
			case okxapi.AssetBillsHistory:
				billType := req.URL.Query().Get("type")
				after := req.URL.Query().Get("after")
				calls = append(calls, billType+":"+after)
				if billType == "339" {
					switch after {
					case "":
						return holdingsReply(200, `{"code":"0","data":[{"billId":"42","type":"339","ccy":"USD","balChg":"-20","ts":"1"}]}`)
					case "42":
						cursorCalls++
						if cursorCalls == 1 {
							return holdingsReply(408, "")
						}
					default:
						t.Fatalf("unexpected cursor %q", after)
					}
				}
				return holdingsReply(200, `{"code":"0","data":[]}`)
			case "/api/v5/asset/asset-valuation":
				calls = append(calls, "reference")
				return holdingsReply(200, `{"code":"0","data":[{"details":{},"totalBal":"20"}]}`)
			default:
				t.Fatalf("unexpected endpoint %s", req.URL.Path)
				return nil, nil
			}
		})}
		result, err := okxInstitution(client, false).collect(ctx, "account", "earn", accounts.Credentials{}, nil)
		expected := []string{"config", "savings", "339:", "339:42", "339:42", "340:", "341:", "342:", "reference"}
		final := wallet.Finish(err)
		if err != nil || !result.Complete || len(result.Items) != 1 || result.Items[0].Quantity.String() != "20" ||
			final.RetryCount != 1 || final.RetryStage == nil || *final.RetryStage != holdingrequest.EarnFixedBills ||
			final.RetryPage == nil || *final.RetryPage != 2 || !reflect.DeepEqual(calls, expected) {
			t.Fatalf("retry replayed wallet or lost principal: calls=%v items=%v complete=%t progress=%+v err=%v", calls, result.Items, result.Complete, final, err)
		}
	})
}

type truncatedHoldingsBody struct{}

func (truncatedHoldingsBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestHoldingReadersRetryWireFailureButNotDeliveredInvalidJSON(t *testing.T) {
	for _, provider := range []string{"binance", "okx"} {
		for _, failure := range []string{"reset", "truncated", "malformed"} {
			t.Run(provider+"/"+failure, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
					defer cancel()
					ctx, wallet := holdingrequest.WithWallet(ctx, holdingrequest.NewGate(nil), make(chan struct{}, 1), nil)
					calls := 0
					client := &http.Client{Transport: holdingsRetryTransport(func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/api/v3/time" {
							return holdingsReply(200, `{"serverTime":1735689600000}`)
						}
						calls++
						if calls == 1 {
							switch failure {
							case "reset":
								return nil, syscall.ECONNRESET
							case "truncated":
								body := io.MultiReader(strings.NewReader(`{"data":`), truncatedHoldingsBody{})
								return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
							case "malformed":
								return holdingsReply(200, `{"data":`)
							}
						}
						return holdingsReply(200, `{"balances":[],"code":"0","data":[]}`)
					})}
					var err error
					if provider == "binance" {
						out := new(struct{ Balances []any })
						err = (&exchange.Reader{HTTP: client}).Do(ctx, http.MethodGet, "/api/v3/account", nil, out)
					} else {
						out := new([]any)
						err = okxapi.NewClient("", client).Get(ctx, okxapi.Credentials{}, "/api/v5/asset/balances", nil, out)
					}
					final := wallet.Finish(err)
					if failure == "malformed" {
						if holdingrequest.Classified(err).Code != holdingrequest.InvalidResponse || calls != 1 || final.RetryCount != 0 {
							t.Fatalf("malformed payload was retried: calls=%d progress=%+v error=%v", calls, final, err)
						}
					} else if err != nil || calls != 2 || final.RetryCount != 1 || final.RetryReason == nil ||
						*final.RetryReason != holdingrequest.ConnectionInterrupted {
						t.Fatalf("wire failure did not recover: calls=%d progress=%+v error=%v", calls, final, err)
					}
				})
			})
		}
	}
}
