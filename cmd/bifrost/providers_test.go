package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/accounts"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/holdings"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type fixtureBroker string

func (b fixtureBroker) Verify(_ context.Context, c accounts.Credentials) (string, error) {
	if c.APIKey != string(b) {
		return "", accounts.ErrInvalid
	}
	return string(b), nil
}

func TestRegisteredBrokerBindingAndRefresh(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	broker := fixtureBroker(rand.Text())
	registered := institution{
		account: accounts.Provider{
			ProviderSupport: accounts.ProviderSupport{
				Provider: "fixture_broker", DisplayName: "合成券商", Wallets: []string{"brokerage"},
				CredentialFields: []string{"apiKey", "apiSecret"},
			},
			Verifier: broker,
		},
		collect: func(ctx context.Context, _, scope string, c accounts.Credentials, _ *collection.PriceBook) (collection.Result, error) {
			if c.APIKey != string(broker) || scope != "brokerage" {
				return collection.Result{}, errors.New("incorrect broker dispatch")
			}
			one := decimal.NewFromInt(1)
			cash := holdings.Item{Wallet: scope, Key: "USD", Asset: "USD", AssetKind: "cash", Class: "other", Quantity: one, Price: &one}
			return collection.Result{ObservedAt: current.BatchTime(ctx), Complete: true, Items: []holdings.Item{cash}}, nil
		},
	}
	registry, service, err := registerInstitutions(db, bytes.Repeat([]byte{1}, 32), []institution{binanceInstitution(nil, true, nil, nil), registered})
	if err != nil {
		t.Fatal(err)
	}
	api := service.Handler()
	req := httptest.NewRequest("POST", "/api/v1/accounts", strings.NewReader(`{"provider":"fixture_broker","alias":"合成券商","apiKey":"`+string(broker)+`","apiSecret":"fixture-only"}`))
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	var account accounts.Account
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &account) != nil || account.Features.TradeReplay || account.Provider != "fixture_broker" {
		t.Fatal("fixture broker binding failed", w.Code)
	}
	if ahead := account.EnabledFrom.Sub(time.Now()); ahead > 0 {
		t.Fatalf("new account is not yet eligible on the collection clock: enabledFrom is %s ahead", ahead)
	}
	srv := registry.currentService(ctx, db, service)
	srv.EnableIndependentSnapshots(nil)
	tasks, err := srv.Refresh(ctx, []string{account.ID}, nil)
	if err != nil || len(tasks) != 1 {
		t.Fatal("broker refresh", tasks, err)
	}
	for {
		batch, err := srv.Load(ctx, tasks[0].Batch, []string{account.ID})
		if err == nil {
			total := batch.Overview().TotalUSD
			if total == nil || !total.Equal(decimal.NewFromInt(1)) {
				t.Fatal("registered provider missing from overview")
			}
			valuation := httptest.NewRecorder()
			srv.Handler().ServeHTTP(valuation, httptest.NewRequestWithContext(ctx, http.MethodGet,
				"/api/v1/valuation?basis=latest&accountIds="+account.ID, nil))
			var totals struct{ StrictTotalUSD, AvailableTotalUSD *string }
			if err := json.Unmarshal(valuation.Body.Bytes(), &totals); valuation.Code != http.StatusOK || err != nil ||
				totals.StrictTotalUSD == nil || *totals.StrictTotalUSD != "1" ||
				totals.AvailableTotalUSD == nil || *totals.AvailableTotalUSD != "1" {
				t.Fatalf("registered provider valuation: HTTP %d %s", valuation.Code, valuation.Body)
			}
			return
		}
		if !errors.Is(err, current.ErrRunning) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}
