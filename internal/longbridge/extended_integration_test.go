package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/auth"
	"bifrost/internal/current"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"
	"bifrost/internal/valuation"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

const equityEvidenceTestUser = "price02"
const equityEvidenceTestPassword = "synthetic-equity-evidence-pass"

func TestExtendedQuoteEvidenceSurvivesServiceRestart(t *testing.T) {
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

	effective := parseClientTime(t, "2026-07-08T08:15:00Z")
	trade := parseClientTime(t, "2026-07-08T08:01:00Z")
	instrument := "instrument:" + account + ":EQ_MU"
	for _, target := range []time.Time{effective.Add(-15 * time.Minute), effective} {
		var observation priceobservations.Observation
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(target.Add(time.Second).Sub(time.Now()))
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260707","20260708","20260709"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
				case "/quote/history-candlesticks":
					body = `{"symbol":"MU.US","candlesticks":[{"timestamp":"1783396800","close":"100"}]}`
				case "/quote/quotes":
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"pre_market_quote":{"last_done":"103.123456789012345678","timestamp":"%d","volume":"7"}}]}`, trade.Unix())
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			request := priceobservations.Request{Class: "us_equity", Provider: "binance", Instrument: instrument,
				Asset: "MU", TargetAt: target, AsOf: time.Now()}
			p := NewProviderWithExtendedTrades(client, effective)
			results, err := priceobservations.ResolveLive(t.Context(), nil, p, request)
			if err != nil || len(results) != 1 || results[0].Quote == nil {
				t.Fatalf("resolve: %+v, %v", results, err)
			}
			observation = results[0]
		})
		if _, err := priceobservations.NewStore(pool).Write(ctx, observation); err != nil {
			t.Fatal(err)
		}
		observed := target.Add(time.Second)
		err = quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}, quantity.Observation{
			Attempt: quantity.Attempt{ID: uuid.NewString(), TargetAt: target, ObservedAt: &observed, FinishedAt: &observed, State: quantity.Complete},
			Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: strings.TrimPrefix(instrument, "instrument:")},
				Quantity: decimal.NewFromInt(2), Class: "us_equity"}},
		})
		if err != nil {
			t.Fatal(err)
		}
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

	for _, tt := range []struct {
		target time.Time
		price  string
	}{
		{effective, "103.123456789012345678"},
		{effective.Add(-15 * time.Minute), "100"},
	} {
		// A new service reads the persisted observation without any Longbridge client.
		api := authentication.Require(current.NewService(ctx, pool, nil).Handler())
		query := url.Values{"accountIds": {account}, "targetAt": {tt.target.Format(time.RFC3339)}, "asOf": {tt.target.Add(2 * time.Second).Format(time.RFC3339)}}
		request := httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated evidence HTTP %d", response.Code)
		}
		request.AddCookie(cookie)
		response = httptest.NewRecorder()
		api.ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, `"priceUsd":"`+tt.price+`"`) {
			t.Fatalf("valuation %s: %d %s", tt.target, response.Code, body)
		}
		if tt.target.Equal(effective) {
			var result valuation.Result
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			var source valuation.Source
			for _, account := range result.Accounts {
				for _, wallet := range account.Wallets {
					if wallet.Wallet == "funding" && len(wallet.Holdings) == 1 {
						source = wallet.Holdings[0].PriceSource
					}
				}
			}
			if source.MarketAt == nil || !source.MarketAt.Equal(trade) ||
				source.TargetAt == nil || !source.TargetAt.Equal(effective) ||
				source.ReceivedAt == nil || !source.ReceivedAt.Equal(effective.Add(time.Second)) {
				t.Fatalf("reopened valuation has unexpected market, target or retrieval time: %s", body)
			}
			for _, evidence := range []string{`"sourceSession":"pre_market"`, `"tradingDay":"2026-07-08"`,
				`"valueUsd":"206.246913578024691356"`} {
				if !strings.Contains(body, evidence) {
					t.Fatalf("missing %s from reopened valuation: %s", evidence, body)
				}
			}
		} else if strings.Contains(body, `"sourceSession":`) {
			t.Fatalf("old session evidence changed: %s", body)
		}
	}
}
