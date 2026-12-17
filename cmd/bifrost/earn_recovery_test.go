package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/accounts"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/holdingrequest"

	"github.com/jackc/pgx/v5/pgxpool"
)

type earnTransport struct {
	denied        atomic.Bool
	flexibleReads atomic.Int32
	lockedReads   atomic.Int32
}

func (f *earnTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := http.StatusOK, ""
	switch req.URL.Path {
	case "/api/v3/time":
		body = fmt.Sprintf(`{"serverTime":%d}`, time.Now().UnixMilli())
	case "/sapi/v1/simple-earn/flexible/position":
		f.flexibleReads.Add(1)
		body = `{"total":1,"rows":[{"productId":"USD-test","asset":"USD","totalAmount":"80"}]}`
	case "/sapi/v1/simple-earn/locked/position":
		switch {
		case f.lockedReads.Add(1) == 1:
			status = http.StatusServiceUnavailable
		case f.denied.Load():
			status = http.StatusForbidden
		default:
			body = `{"total":0,"rows":[]}`
		}
	default:
		return nil, errors.New("unexpected synthetic request")
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

// Exercise the signed HTTP reader, wallet job and both overview views with the same batches.
func TestEarnRetryThenPreviousAccountSnapshot(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := db.QueryRow(ctx, "INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from) VALUES(gen_random_uuid(),'binance',gen_random_uuid()::text,'earn fixture',$1) RETURNING id::text", time.Now()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, query := range []string{
			"DELETE FROM bifrost.current_items WHERE account_id=$1",
			"DELETE FROM bifrost.current_runs WHERE account_id=$1",
			"DELETE FROM bifrost.current_batches WHERE accounts ? $1",
			"DELETE FROM bifrost.accounts WHERE id=$1",
		} {
			if _, err := db.Exec(ctx, query, id); err != nil {
				t.Error(err)
			}
		}
	}()
	transport := &earnTransport{}
	gate := holdingrequest.NewGate(holdingrequest.PostgresBans{Pool: db})
	institution := binanceInstitution(&http.Client{Transport: gate.Protect(transport)}, false, nil, nil)
	service := current.NewService(ctx, db, func(ctx context.Context, id, scope string, prices *collection.PriceBook) (collection.Result, error) {
		return institution.collect(ctx, id, scope, accounts.Credentials{}, prices)
	})
	service.SetRequestGate(gate)
	service.Validate = func(context.Context, string) error { return nil }
	service.LookupAccount = func(context.Context, string) (current.AccountMetadata, error) {
		return current.AccountMetadata{Provider: "binance", Scopes: []string{"earn"}}, nil
	}
	refresh := func() current.Batch {
		t.Helper()
		tasks, err := service.Refresh(ctx, []string{id}, nil)
		if err != nil || len(tasks) != 1 || tasks[0].State != "started" {
			t.Fatalf("refresh: %v, %v", tasks, err)
		}
		for {
			batch, err := service.Load(ctx, tasks[0].Batch, []string{id})
			if err == nil {
				return batch
			}
			if !errors.Is(err, current.ErrRunning) {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	first := refresh()
	if total := first.Overview().TotalUSD; total == nil || total.String() != "80" || transport.flexibleReads.Load() != 1 || transport.lockedReads.Load() != 2 {
		t.Fatalf("first batch: total %v, flexible reads %d, locked reads %d", total, transport.flexibleReads.Load(), transport.lockedReads.Load())
	}
	statuses, err := service.Status(ctx, first.ID)
	if err != nil || len(statuses) != 1 || statuses[0].RetryCount != 1 || statuses[0].State != "succeeded" {
		t.Fatalf("recovered wallet status: %+v, %v", statuses, err)
	}
	progress := statuses[0].Progress
	if progress.RetryStage == nil || *progress.RetryStage != holdingrequest.EarnLocked || progress.RetryPage == nil || *progress.RetryPage != 1 {
		t.Fatalf("lost failed page after recovery: %+v", progress)
	}
	transport.denied.Store(true)
	second := refresh()
	if second.Overview().TotalUSD != nil || transport.flexibleReads.Load() != 2 || transport.lockedReads.Load() != 3 {
		t.Fatal("second batch should retain its failed observation without retrying permission errors")
	}
	req := httptest.NewRequest("GET", "/api/v1/overview?basis=latest&accountFallback=true&accountIds="+id, nil)
	rec := httptest.NewRecorder()
	service.Handler().ServeHTTP(rec, req)
	var overview struct {
		Batch   string  `json:"batchId"`
		Total   *string `json:"totalUsd"`
		Display struct {
			Total *string `json:"totalUsd"`
		} `json:"display"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &overview) != nil || overview.Batch != second.ID || overview.Total != nil || overview.Display.Total == nil || *overview.Display.Total != "80" {
		t.Fatalf("dashboard should retain first valuation beside failed observation: %d %s", rec.Code, rec.Body)
	}
}

func TestEarnRetryAcrossBeijingMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60))
		midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		time.Sleep(time.Until(midnight.Add(-100 * time.Millisecond)))
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		ctx, _ = holdingrequest.WithWallet(ctx, holdingrequest.NewGate(nil), make(chan struct{}, 1), nil)
		client := &http.Client{Transport: &earnTransport{}}
		result, err := binanceInstitution(client, false, nil, nil).collect(ctx, "fixture", "earn", accounts.Credentials{}, nil)
		if err != nil || !result.Complete || result.ObservedAt.Before(midnight) || result.ObservedAt.After(time.Now()) {
			t.Fatalf("completion across midnight: observed %s, now %s, error %v", result.ObservedAt, time.Now(), err)
		}
	})
}
