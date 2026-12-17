package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestWorkspaceSharedPriceSurvivesOKXTimeout(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); pool.Close() }()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const insert = "INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from) VALUES(gen_random_uuid(),$1,gen_random_uuid()::text,'market fixture',now()-interval '1 minute') RETURNING id::text"
	var binanceID, okxID string
	for provider, id := range map[string]*string{"binance": &binanceID, "okx": &okxID} {
		if err := pool.QueryRow(ctx, insert, provider).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	asset := "SHARED" + strings.ReplaceAll(binanceID, "-", "")
	missing := "MISSING" + strings.ReplaceAll(okxID, "-", "")
	transport := holdingsRetryTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/api/v3/exchangeInfo":
			body = fmt.Sprintf(`{"symbols":[
				{"symbol":"USDTUSD","baseAsset":"USDT","quoteAsset":"USD","status":"TRADING","isSpotTradingAllowed":true},
				{"symbol":"%[1]sUSDT","baseAsset":"%[1]s","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":true}]}`, asset)
		case "/api/v3/ticker/bookTicker":
			body = fmt.Sprintf(`[
				{"symbol":"USDTUSD","bidPrice":"0.8","askPrice":"0.8","bidQty":"1","askQty":"1"},
				{"symbol":"%sUSDT","bidPrice":"12.5","askPrice":"12.5","bidQty":"1","askQty":"1"}]`, asset)
		case "/api/v5/market/tickers":
			<-req.Context().Done()
			return nil, req.Context().Err()
		default:
			return nil, fmt.Errorf("unexpected market fixture path %s", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	svc := current.NewService(ctx, pool, func(_ context.Context, account, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		symbol := asset
		if account == okxID {
			symbol = missing
		}
		return collection.Result{Complete: true, ObservedAt: time.Now(), Items: []holdings.Item{
			{Wallet: wallet, Key: symbol, Asset: symbol, Class: "other", Quantity: decimal.NewFromInt(2)},
		}}, nil
	})
	svc.Validate = func(context.Context, string) error { return nil }
	svc.LookupAccount = func(_ context.Context, id string) (current.AccountMetadata, error) {
		if id == okxID {
			return current.AccountMetadata{Provider: "okx", Scopes: []string{"trading"}}, nil
		}
		return current.AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}, nil
	}
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Request = time.Second
	timeouts.Price = 750 * time.Millisecond
	timeouts.Round = 3 * time.Second
	gate := holdingrequest.NewGate(nil)
	svc.SetRequestGate(gate)
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, gate, 4, 4))
	svc.EnableIndependentSnapshots(nil)
	configurePublicPrices(svc, &http.Client{Transport: gate.Protect(transport)}, false)
	tasks, err := svc.Refresh(ctx, []string{binanceID, okxID}, nil)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("refresh: %+v %v", tasks, err)
	}
	for {
		var shared, fallback *string
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT state FROM bifrost.collection_price_tasks WHERE target_at=$1 AND instrument=$2 AND state<>'running'),
			(SELECT okx_fallback_reason FROM bifrost.collection_price_tasks WHERE target_at=$1 AND instrument=$3 AND state<>'running')`,
			tasks[0].TargetAt, "crypto:"+asset, "crypto:"+missing).Scan(&shared, &fallback); err != nil {
			t.Fatal(err)
		}
		if shared != nil && fallback != nil {
			if *shared != "succeeded" || *fallback != "price_source_timeout" {
				t.Fatalf("shared state = %s, OKX fallback reason = %s", *shared, *fallback)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("market jobs did not settle")
		case <-time.After(10 * time.Millisecond):
		}
	}
	obs, err := priceobservations.NewStore(pool).QuoteAtTarget(ctx,
		priceobservations.Key{Instrument: "crypto:" + asset, Scope: priceobservations.Shared}, *tasks[0].TargetAt)
	if err != nil || obs == nil || obs.Quote.Price.String() != "10" {
		t.Fatalf("shared converted quote: %+v %v", obs, err)
	}
}

func TestPublicMarketDiagnosticsClassifyFailuresAndReportRetries(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	for _, tc := range []struct{ name, scope, reason string }{
		{"shared outage", "shared", "price_source_failed"},
		{"fallback outage", "okx_usdt_fallback", "price_source_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			pool, err := pgxpool.New(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if err := migrations.Apply(ctx, pool); err != nil {
				t.Fatal(err)
			}
			var id string
			if err := pool.QueryRow(ctx, `INSERT INTO bifrost.accounts (id,provider,external_account_id,alias,enabled_from)
				VALUES(gen_random_uuid(),'okx',gen_random_uuid()::text,'market diagnostics',now()-interval '1 minute') RETURNING id::text`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			asset := "RETRY" + strings.ReplaceAll(id, "-", "")
			failurePath := "/api/v3/ticker/bookTicker"
			if tc.scope == "okx_usdt_fallback" {
				failurePath = "/api/v5/market/tickers"
			}
			var calls atomic.Int32
			transport := holdingsRetryTransport(func(req *http.Request) (*http.Response, error) {
				path := req.URL.Path
				if path == failurePath {
					calls.Add(1)
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader("synthetic private diagnostic"))}, nil
				}
				body := `{"symbols":[]}`
				if path == "/api/v3/ticker/bookTicker" {
					body = `[]`
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			svc := current.NewService(ctx, pool, func(_ context.Context, _, wallet string, _ *collection.PriceBook) (collection.Result, error) {
				return collection.Result{Complete: true, ObservedAt: time.Now(), Items: []holdings.Item{
					{Wallet: wallet, Asset: asset, Key: asset, Class: "other", Quantity: decimal.NewFromInt(1)},
				}}, nil
			})
			svc.LookupAccount = func(context.Context, string) (current.AccountMetadata, error) {
				return current.AccountMetadata{Provider: "okx", Scopes: []string{"funding"}}, nil
			}
			svc.Validate = func(context.Context, string) error { return nil }
			svc.SetRequestGate(holdingrequest.NewGate(nil))
			svc.EnableIndependentSnapshots(nil)
			configurePublicPrices(svc, &http.Client{Transport: transport}, false)
			if _, err := svc.Refresh(ctx, []string{id}, nil); err != nil {
				t.Fatal(err)
			}
			waiting := false
			for ctx.Err() == nil {
				w := httptest.NewRecorder()
				svc.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/sync/diagnostics", nil))
				var result struct {
					Prices []struct {
						Instrument, Scope, State, Reason string
						NextRetryAt                      *time.Time
						RetryCount                       *int
					}
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
					t.Fatalf("diagnostics HTTP %d", w.Code)
				}
				for _, row := range result.Prices {
					if row.Instrument != "crypto:"+asset || row.Scope != tc.scope {
						continue
					}
					waiting = waiting || row.NextRetryAt != nil
					if row.State == "failed" {
						if !waiting || row.Reason != tc.reason || row.RetryCount == nil || *row.RetryCount != 2 || calls.Load() != 3 || row.NextRetryAt != nil {
							t.Fatalf("expected two actual retries and prior waiting state, got %+v (waiting %v, requests %d)", row, waiting, calls.Load())
						}
						return
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatal("no terminal market diagnostic for ", tc.scope)
		})
	}
}
