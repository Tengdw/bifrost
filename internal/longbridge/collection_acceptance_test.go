package longbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/auth"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/valuation"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestSharedEquityCollectionThroughProtectedAPI(t *testing.T) {
	dsn := os.Getenv("BIFROST_PRICE_ACCEPTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires dedicated isolated PostgreSQL for price acceptance")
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
	a, b := uuid.NewString(), uuid.NewString()
	_, err = pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		SELECT id,'binance',id::text,'synthetic equity', '2026-01-01 UTC' FROM unnest(ARRAY[$1,$2]::uuid[]) id`, a, b)
	if err != nil {
		t.Fatal(err)
	}
	// Session expiry is checked against PostgreSQL time, so sign in before the market clock is frozen.
	const origin = "https://bifrost-acceptance.test"
	authentication, err := auth.New(pool, origin)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetAdmin(ctx, pool, equityEvidenceTestUser, equityEvidenceTestPassword, false); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, origin+"/api/v1/auth/login",
		strings.NewReader(`{"username":"`+equityEvidenceTestUser+`","password":"`+equityEvidenceTestPassword+`"}`))
	login.Header.Set("Origin", origin)
	loggedIn := httptest.NewRecorder()
	authentication.Handler().ServeHTTP(loggedIn, login)
	if loggedIn.Code != http.StatusNoContent || len(loggedIn.Result().Cookies()) != 1 {
		t.Fatalf("synthetic login: HTTP %d", loggedIn.Code)
	}
	cookie := loggedIn.Result().Cookies()[0]

	synctest.Test(t, func(t *testing.T) {
		target := parseClientTime(t, "2026-11-29T18:00:00Z")
		time.Sleep(target.Add(time.Second).Sub(time.Now()))
		pool, err := pgxpool.New(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		authentication, err := auth.New(pool, origin)
		if err != nil {
			t.Fatal(err)
		}
		previousTrade := parseClientTime(t, "2026-11-27T21:58:00Z")
		overnightTrade := parseClientTime(t, "2026-11-30T02:25:00Z")
		var phase, quoteRequests atomic.Int32
		client := clientWithHTTP(t, func(req *http.Request) (int, string) {
			var data string
			switch req.URL.Path {
			case "/quote/markets/trading-days":
				data = `{"trade_day":["20261127","20261130"],"half_trade_day":["20261127"]}`
			case "/quote/static-info":
				data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
			case "/quote/history-candlesticks":
				data = `{"symbol":"MU.US","candlesticks":[]}`
			case "/quote/trades":
				data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"103.000000001","timestamp":"%d","volume":"1","trade_session":2}]}`, previousTrade.Unix())
			case "/quote/quotes":
				requestNumber := quoteRequests.Add(1)
				if phase.Load() == 0 {
					<-req.Context().Done()
					return http.StatusRequestTimeout, "{}"
				}
				if phase.Load() == 2 || (phase.Load() == 3 && requestNumber == 1) {
					return http.StatusRequestTimeout, `{"code":301604,"message":"private synthetic upstream detail"}`
				}
				night := `{"last_done":"0","timestamp":"0","volume":"0"}`
				if phase.Load() == 3 {
					night = fmt.Sprintf(`{"last_done":"104","timestamp":"%d","volume":"1"}`, overnightTrade.Unix())
				}
				data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"over_night_quote":%s,"post_market_quote":{"last_done":"103.000000001","timestamp":"%d","volume":"7"}}]}`, night, previousTrade.Unix())
			default:
				t.Errorf("unexpected Longbridge request %s", req.URL.Path)
				return http.StatusBadRequest, "{}"
			}
			return http.StatusOK, `{"code":0,"data":` + data + `}`
		})
		equity := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
		service := current.NewService(t.Context(), pool, func(_ context.Context, id, wallet string, _ *collection.PriceBook) (collection.Result, error) {
			items := []holdings.Item{{Wallet: wallet, Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", Quantity: decimal.NewFromInt(2)}}
			if phase.Load() == 3 && id == b {
				items = append(items, holdings.Item{Wallet: wallet, Key: "USD", Asset: "USD", AssetKind: "cash", Class: "other", Quantity: decimal.NewFromInt(1)})
			}
			return collection.Result{ObservedAt: time.Now(), Complete: true, Items: items}, nil
		})
		service.Validate = func(context.Context, string) error { return nil }
		service.LookupAccount = func(context.Context, string) (current.AccountMetadata, error) {
			return current.AccountMetadata{Provider: "binance", Scopes: []string{"funding"}}, nil
		}
		service.SetRequestGate(holdingrequest.NewGate(nil))
		service.EnableIndependentSnapshots(equity)
		service.IndependentSnapshots = true
		api := authentication.Require(service.Handler())
		request := func(path string, signed bool, status int, result any) {
			t.Helper()
			r := httptest.NewRequest(http.MethodGet, origin+path, nil)
			if signed {
				r.AddCookie(cookie)
			}
			response := httptest.NewRecorder()
			api.ServeHTTP(response, r)
			if response.Code != status || response.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(response.Body.String(), "private synthetic upstream detail") {
				t.Fatalf("GET %s returned HTTP %d: %s", path, response.Code, response.Body)
			}
			if result != nil {
				if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
					t.Fatal(err)
				}
			}
		}
		const progress = "/api/v1/sync/progress?includePriceDetails=true"
		const history = "/api/v1/sync/price-history?instrument=legacy%3Aus_equity%3AMU&scope=shared"
		request(progress, false, http.StatusUnauthorized, nil)
		request(history, false, http.StatusUnauthorized, nil)

		type price struct {
			PriceUSD, EquityFallback, SourceSession, Source string
			MarketAt                                        time.Time
		}
		type detail struct {
			TargetAt                   time.Time
			Instrument, Status, Reason string
			Price, PreviousSuccess     *price
			RetryCount                 *int
		}
		type counters struct {
			TargetAt                 time.Time
			Total, Succeeded, Failed int
			Details                  []detail
		}
		for i, round := range []struct {
			at, price, fallback, reason string
			total, failures             int
		}{
			{"2026-11-29T18:00:00Z", "103.000000001", "market_closed", "", 1, 0},
			{"2026-11-30T02:00:00Z", "103.000000001", "session_no_trades", "", 1, 0},
			{"2026-11-30T02:15:00Z", "", "", "price_source_timeout", 1, 1},
			{"2026-11-30T02:30:00Z", "104", "", "", 2, 0},
		} {
			target = parseClientTime(t, round.at)
			if i != 0 {
				time.Sleep(target.Add(time.Second).Sub(time.Now()))
			}
			phase.Store(int32(i))
			quoteRequests.Store(0)
			tasks, err := service.Refresh(t.Context(), []string{a, b}, []string{"funding"})
			if err != nil || len(tasks) != 2 {
				t.Fatalf("refresh %s: %v (%+v)", round.at, err, tasks)
			}

			var report struct{ Quantity, Prices counters }
			timeout := time.Now().Add(90 * time.Second)
			for {
				request(progress+"&accountIds="+a+"&accountIds="+b, true, http.StatusOK, &report)
				if report.Quantity.Succeeded == 2 && report.Quantity.TargetAt.Equal(target) &&
					report.Prices.TargetAt.Equal(target) && report.Prices.Succeeded+report.Prices.Failed == round.total {
					break
				}
				if !time.Now().Before(timeout) {
					t.Fatalf("round %s never finished: %+v", round.at, report)
				}
				time.Sleep(100 * time.Millisecond)
			}
			if report.Prices.Total != round.total || report.Prices.Failed != round.failures {
				t.Fatalf("round %s counters: %+v", round.at, report.Prices)
			}
			var selected struct{ Quantity, Prices counters }
			request(progress+"&accountIds="+a, true, http.StatusOK, &selected)
			if selected.Quantity.Total != 1 || selected.Prices.Total != report.Prices.Total || !selected.Prices.TargetAt.Equal(target) {
				t.Fatalf("account selection changed workspace scope: %+v", selected)
			}
			index := slices.IndexFunc(report.Prices.Details, func(row detail) bool { return row.Instrument == "legacy:us_equity:MU" })
			if index < 0 {
				t.Fatalf("round %s missing shared MU: %+v", round.at, report.Prices.Details)
			}
			mu := report.Prices.Details[index]
			if mu.Reason != round.reason {
				t.Fatalf("round %s price detail: %+v", round.at, mu)
			}
			if round.failures > 0 {
				if mu.Price != nil || mu.PreviousSuccess == nil || mu.PreviousSuccess.EquityFallback != "session_no_trades" {
					t.Fatalf("failed round lost previous successful evidence: %+v", mu)
				}
			} else {
				session, market := "post_market", previousTrade
				if i == 3 {
					session, market = "overnight", overnightTrade
				}
				if mu.Price == nil || mu.PreviousSuccess != nil || mu.Price.PriceUSD != round.price ||
					mu.Price.EquityFallback != round.fallback || mu.Price.SourceSession != session || !mu.Price.MarketAt.Equal(market) {
					t.Fatalf("round %s actual price: %+v (%+v)", round.at, mu, mu.Price)
				}
				if i == 0 && mu.Price.Source != "longbridge-post-market-trade" {
					t.Fatalf("timed-out snapshot hid the persisted source: %+v", mu.Price)
				}
				if i == 3 && (mu.RetryCount == nil || *mu.RetryCount != 1) {
					t.Fatalf("recovered request lost its retry evidence: %+v", mu)
				}
			}
			var holdings struct {
				Items []struct {
					Quantity, ValueUSD *string
					Price              *price
					PriceSnapshot      struct{ State, Reason string }
					Valuation          valuation.Holding
				}
			}
			request("/api/v1/holdings?accountIds="+a+"&snapshotStatus=true&batchId="+tasks[0].Batch, true, http.StatusOK, &holdings)
			if len(holdings.Items) != 1 {
				t.Fatalf("round %s holdings: %+v", round.at, holdings)
			}
			row := holdings.Items[0]
			wantPrice, wantFallback, wantState := round.price, round.fallback, valuation.Observed
			if round.failures > 0 {
				wantPrice, wantFallback, wantState = "103.000000001", "session_no_trades", valuation.Carried
				if row.Price != nil || row.ValueUSD != nil || row.PriceSnapshot.State != "failed" || row.PriceSnapshot.Reason != round.reason {
					t.Fatalf("failed round supplied a strictly observed value: %+v", row)
				}
			} else if row.Price == nil || row.Price.PriceUSD != wantPrice || row.Price.EquityFallback != wantFallback || row.PriceSnapshot.State != "succeeded" {
				t.Fatalf("round %s frozen price: %+v", round.at, row)
			}

			var overview valuation.Result
			request("/api/v1/valuation?accountIds="+a+"&targetAt="+target.Format(time.RFC3339)+"&asOf="+time.Now().UTC().Format(time.RFC3339Nano), true, http.StatusOK, &overview)
			if len(overview.Accounts) != 1 {
				t.Fatalf("round %s valuation accounts: %+v", round.at, overview.Accounts)
			}
			wallets := overview.Accounts[0].Wallets
			funding := slices.IndexFunc(wallets, func(wallet valuation.Wallet) bool { return wallet.Wallet == "funding" })
			if funding < 0 || len(wallets[funding].Holdings) != 1 {
				t.Fatalf("round %s funding valuation: %+v", round.at, wallets)
			}
			h := wallets[funding].Holdings[0]
			for _, value := range []valuation.Holding{h, row.Valuation} {
				if value.Quantity == nil || value.Quantity.String() != "2" || value.UnitUSD == nil || value.UnitUSD.String() != wantPrice ||
					value.PriceSource.State != wantState || value.PriceSource.Reason != round.reason || string(value.PriceSource.EquityFallback) != wantFallback {
					t.Fatalf("round %s valuation evidence: %+v", round.at, value)
				}
			}
		}
		api = authentication.Require(current.NewService(t.Context(), pool, nil).Handler())
		var readback struct{ Rows []detail }
		request(history, true, http.StatusOK, &readback)
		if len(readback.Rows) != 4 || readback.Rows[0].Price == nil || readback.Rows[0].Price.PriceUSD != "104" ||
			readback.Rows[1].Status != "failed" || readback.Rows[1].Reason != "price_source_timeout" || readback.Rows[1].Price != nil ||
			readback.Rows[2].Price == nil || readback.Rows[2].Price.EquityFallback != "session_no_trades" ||
			readback.Rows[3].Price == nil || readback.Rows[3].Price.EquityFallback != "market_closed" || readback.Rows[3].Price.Source != "longbridge-post-market-trade" {
			t.Fatalf("history after service recreation: %+v", readback.Rows)
		}
	})
}
