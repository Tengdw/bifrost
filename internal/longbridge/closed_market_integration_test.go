package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/auth"
	"bifrost/internal/current"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestEquityFallbackEvidenceAfterReopen(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	account := uuid.NewString()
	_, err = pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES ($1,'binance',$2,'synthetic equity','2026-01-01 UTC')`, account, account)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost"
	if err := auth.SetAdmin(ctx, pool, equityEvidenceTestUser, equityEvidenceTestPassword, false); err != nil {
		t.Fatal(err)
	}
	authentication, err := auth.New(pool, origin)
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"`+equityEvidenceTestUser+`","password":"`+equityEvidenceTestPassword+`"}`))
	login.Header.Set("Origin", origin)
	response := httptest.NewRecorder()
	authentication.Handler().ServeHTTP(response, login)
	if response.Code != http.StatusNoContent || len(response.Result().Cookies()) != 1 {
		t.Fatalf("synthetic login failed: %d %s", response.Code, response.Body)
	}
	cookie := response.Result().Cookies()[0]

	effective := parseClientTime(t, "2026-11-27T21:45:00Z")
	trade := parseClientTime(t, "2026-11-27T21:58:00Z")
	instrument := "instrument:" + account + ":EQ_MU"
	for _, tt := range []struct {
		name, target, price, state, fallback, reason string
		status                                       int
	}{
		{"live half-day after-hours poll", "2026-11-27T21:59:00Z", "103", "observed", "", "", 200},
		{"post-session timeout does not promote the poll", "2026-11-27T22:15:00Z", "", "unknown", "", "price_source_timeout", 408},
		{"verified ticks survive post-session snapshot timeout", "2026-11-27T22:30:00Z", "103", "observed", "market_closed", "", 408},
		{"new policy on weekend", "2026-11-28T18:00:00Z", "103", "observed", "market_closed", "", 200},
		{"confirmed empty overnight session", "2026-11-30T02:00:00Z", "103", "observed", "session_no_trades", "", 200},
		{"request timed out", "2026-11-30T02:15:00Z", "103", "carried", "session_no_trades", "price_source_timeout", 408},
		{"permission denied", "2026-11-30T02:30:00Z", "103", "carried", "session_no_trades", "price_source_permission_denied", 403},
		{"overnight unavailable", "2026-11-30T03:00:00Z", "103", "carried", "session_no_trades", "equity_session_unverified", 200},
		{"regular market stops overnight carry", "2026-11-30T14:30:00Z", "", "unknown", "", "no_eligible_equity_quote", 200},
		{"regular final trade survives weekend readback", "2026-12-05T15:45:00Z", "103", "observed", "market_closed", "", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := parseClientTime(t, tt.target)
			lastRegular := target.Month() == time.December
			regularTick := parseClientTime(t, "2026-12-04T20:59:59Z")
			var observation priceobservations.Observation
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(target.Add(time.Second).Sub(time.Now()))
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}`
						if lastRegular {
							body = `{"trade_day":["20261204","20261207"]}`
						}
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						if tt.status != 200 {
							return tt.status, `{"code":301604,"message":"private synthetic upstream detail"}`
						}
						if lastRegular {
							body = `{"secu_quote":[{"symbol":"MU.US","post_market_quote":{"timestamp":0,"last_done":"0","volume":0}}]}`
							break
						}
						overnight := `{"last_done":"0","timestamp":"0","volume":"0"}`
						if tt.reason == "equity_session_unverified" {
							overnight = "null"
						}
						body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"100","timestamp":"%d","over_night_quote":%s,"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"7"}}]}`, trade.Unix(), overnight, trade.Unix())
					case "/quote/trades":
						if tt.price == "" {
							body = `{"symbol":"MU.US","trades":[]}`
							break
						}
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"103","timestamp":"%d","volume":"1","trade_session":2}]}`, trade.Unix())
						if lastRegular {
							body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"103","timestamp":"%d","volume":"1","trade_session":0}]}`, regularTick.Unix())
						}
					case "/quote/intraday":
						body = `{"symbol":"MU.US","lines":[]}`
					case "/quote/history-candlesticks":
						if lastRegular {
							body = `{"symbol":"MU.US","candlesticks":[]}`
							break
						}
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"100"}]}`, parseClientTime(t, "2026-11-27T05:00:00Z").Unix())
					default:
						t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + body + `}`
				})
				results, err := priceobservations.ResolveLive(t.Context(), nil, NewProviderWithExtendedTrades(client, effective), priceobservations.Request{
					Class: "us_equity", Provider: "binance", Instrument: instrument, Asset: "MU", TargetAt: target, AsOf: time.Now(),
				})
				if err != nil || len(results) != 1 {
					t.Fatalf("resolve = %+v, %v", results, err)
				}
				observation = results[0]
			})
			store := priceobservations.NewStore(pool)
			if _, err := store.Write(ctx, observation); err != nil {
				t.Fatal(err)
			}
			if tt.reason != "" {
				failure, err := store.LatestFailure(ctx, observation.Key, target)
				if err != nil || failure == nil || !failure.TargetAt.Equal(target) || string(failure.Reason) != tt.reason {
					t.Fatalf("reopened failure = %+v, %v; want %s", failure, err, tt.reason)
				}
				if observation.Quote != nil {
					t.Fatalf("failed request returned a fresh quote: %+v", observation)
				}
			}
			observed := target.Add(time.Second)
			if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}, quantity.Observation{
				Attempt: quantity.Attempt{ID: uuid.NewString(), TargetAt: target, ObservedAt: &observed, FinishedAt: &observed, State: quantity.Complete},
				Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: strings.TrimPrefix(instrument, "instrument:")},
					Quantity: decimal.NewFromInt(2), Class: "us_equity"}},
			}); err != nil {
				t.Fatal(err)
			}

			api := authentication.Require(current.NewService(ctx, pool, nil).Handler())
			query := url.Values{"accountIds": {account}, "targetAt": {target.Format(time.RFC3339)}, "asOf": {target.Add(2 * time.Second).Format(time.RFC3339)}}
			request := httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil)
			response := httptest.NewRecorder()
			api.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated valuation HTTP %d", response.Code)
			}
			request.AddCookie(cookie)
			response = httptest.NewRecorder()
			api.ServeHTTP(response, request)
			body := response.Body.String()
			price := "null"
			if tt.price != "" {
				price = `"` + tt.price + `"`
			}
			if response.Code != http.StatusOK || !strings.Contains(body, `"priceUsd":`+price) || !strings.Contains(body, `"quantity":"2"`) ||
				strings.Contains(body, "private synthetic upstream detail") {
				t.Fatalf("valuation HTTP %d: %s", response.Code, body)
			}
			type valuedWallet struct {
				Wallet         string
				StrictTotalUSD *string `json:"strictTotalUsd"`
				Holdings       []struct {
					PriceSource struct {
						State, Reason, EquityFallback, MarketAt, SourceSession string
					}
				}
			}
			var valuation struct {
				Accounts []struct{ Wallets []valuedWallet }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &valuation); err != nil || len(valuation.Accounts) != 1 {
				t.Fatalf("valuation account not readable: %v %s", err, body)
			}
			wallets := valuation.Accounts[0].Wallets
			funding := slices.IndexFunc(wallets, func(wallet valuedWallet) bool { return wallet.Wallet == "funding" })
			if funding < 0 || len(wallets[funding].Holdings) != 1 {
				t.Fatalf("valuation funding holding not readable: %s", body)
			}
			if strict := wallets[funding].StrictTotalUSD; (strict != nil) != (tt.state == "observed") {
				t.Fatalf("unexpected strict total for state %s: %s", tt.state, body)
			}
			source := wallets[funding].Holdings[0].PriceSource
			if source.State != tt.state || source.Reason != tt.reason || source.EquityFallback != tt.fallback {
				t.Fatalf("price source = %+v; want %s / %s / %s", source, tt.state, tt.reason, tt.fallback)
			}
			if tt.price != "" {
				wantAt, wantSession := trade, "post_market"
				if lastRegular {
					wantAt, wantSession = regularTick, "regular"
				}
				at, err := time.Parse(time.RFC3339, source.MarketAt)
				if err != nil || !at.Equal(wantAt) || source.SourceSession != wantSession {
					t.Fatalf("original market evidence lost: %+v", source)
				}
			}
		})
	}
}
