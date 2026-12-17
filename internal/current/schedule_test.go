package current

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/binance"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStartupSkipsAlreadyObservedAccountInSameSlot(t *testing.T) {
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	batch, account := uuid(), uuid()
	slot := time.Date(2023, 5, 10, 14, 0, 0, 0, beijing)
	at := slot.Add(time.Minute)
	if _, err := pool.Exec(ctx, "INSERT INTO bifrost.current_batches(id,requested_at,accounts) VALUES($1,$2,to_jsonb($3::text[]))", batch, at, []string{account}); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM bifrost.current_batches WHERE id=$1", batch)
	defer pool.Exec(ctx, "DELETE FROM bifrost.current_runs WHERE batch_id=$1", batch)
	for _, wallet := range holdings.WalletNames {
		if _, err := pool.Exec(ctx, "INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete) VALUES($1,$2,$3,'partial',$4,true)", batch, account, wallet, at); err != nil {
			t.Fatal(err)
		}
	}
	// Context cancellation ensures that a regression can be examined without emitting any HTTP traffic.
	serviceCtx, cancel := context.WithCancel(ctx)
	cancel()
	svc := NewService(serviceCtx, pool, func(context.Context, string, string, *binance.PriceBook) (binance.Result, error) {
		return binance.Result{}, errors.New("unexpected collection")
	})
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{account}, nil }
	if err := svc.collectPeriod(ctx, slot, at); err != nil {
		t.Fatal(err)
	}
	var batches int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM bifrost.current_batches WHERE accounts ? $1", account).Scan(&batches); err != nil {
		t.Fatal(err)
	}
	if batches != 1 {
		t.Fatalf("a restart created %d batches for an already-observed account", batches)
	}
}

func TestSchedulerReacquiresLockAfterDatabaseDisconnect(t *testing.T) {
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	svc := NewService(ctx, pool, nil)
	lost, err := svc.acquireSchedulerLock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lost.Close(context.Background())
	var terminated bool
	if err := pool.QueryRow(ctx, "SELECT pg_terminate_backend($1, 2000)", int32(lost.PgConn().PID())).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate test scheduler connection: %v, %v", terminated, err)
	}
	other, err := svc.acquireSchedulerLock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	shared, fallback := "crypto:ORPHAN-SHARED-"+uuid(), "crypto:ORPHAN-OKX-"+uuid()
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.collection_price_tasks
		(target_at,instrument,started_at,state,claim_id,okx_fallback_state,okx_claim_id,okx_started_at)
		VALUES (date_trunc('minute',now()),$1,now(),'running',gen_random_uuid(),NULL,NULL,NULL),
		       (date_trunc('minute',now()),$2,now(),'failed',gen_random_uuid(),'running',gen_random_uuid(),now())`, shared, fallback); err != nil {
		t.Fatal(err)
	}
	collected := make(chan struct{}, 1)
	svc.AllAccounts = func(context.Context) ([]string, error) {
		collected <- struct{}{}
		return nil, context.Canceled
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runScheduler(lost)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-collected:
		t.Fatal("scheduled while another session held the lock")
	case <-done:
		t.Fatal("scheduler exited on connection loss")
	case <-time.After(1500 * time.Millisecond):
	}
	if err := other.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-collected:
	case <-ctx.Done():
		t.Fatal("scheduler did not resume after lock release")
	}
	response := historyRequest(t, svc, "/api/v1/sync/diagnostics")
	var diagnostics collectionDiagnosis
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &diagnostics) != nil {
		t.Fatalf("diagnostics HTTP %d", response.Code)
	}
	want := map[string]string{shared: "shared", fallback: "okx_usdt_fallback"}
	for _, price := range diagnostics.Prices {
		if want[price.Instrument] != price.Scope {
			continue
		}
		if price.State != "interrupted" || price.Reason != "scheduler_reconnected" || price.DurationMS == nil {
			t.Errorf("orphaned price retained an active state after reconnect: %+v", price)
		}
		delete(want, price.Instrument)
	}
	if len(want) != 0 {
		t.Fatalf("missing orphaned price diagnostics: %v", want)
	}
	if duplicate, err := svc.acquireSchedulerLock(ctx); err == nil {
		duplicate.Close(ctx)
		t.Fatal("resumed without holding the scheduler lock")
	}
}
