package current

import (
	"context"
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDashboardBatchAfterAccountBinding(t *testing.T) {
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	first, second, added := uuid(), uuid(), uuid()
	accounts := []string{first, second, added}
	var batches []string
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.current_runs WHERE batch_id::text=ANY($1)", batches); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.current_batches WHERE id::text=ANY($1)", batches); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id::text=ANY($1)", accounts); err != nil {
			t.Error(err)
		}
	})
	for i, account := range accounts {
		at := start
		if i == 2 {
			at = start.Add(time.Minute)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from)
			VALUES($1,$2,'synthetic',$3)`, account, "dashboard-"+account, at); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(context.Context) ([]string, error) { return accounts, nil }
	insert := func(at time.Duration, ids ...string) string {
		t.Helper()
		id := uuid()
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts)
			VALUES($1,$2,to_jsonb($3::text[]))`, id, start.Add(at), ids); err != nil {
			t.Fatal(err)
		}
		batches = append(batches, id)
		for _, account := range ids {
			if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state)
				SELECT $1,$2,wallet,'failed' FROM unnest($3::text[]) AS wallet`, id, account, holdings.WalletNames); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	check := func(want string) {
		t.Helper()
		b, err := svc.loadDashboardBatch(ctx)
		if err != nil || b.ID != want || len(b.Accounts) != len(accounts) {
			t.Fatalf("dashboard batch = %s, accounts = %d, err = %v; want %s", b.ID, len(b.Accounts), err, want)
		}
	}
	check(insert(time.Second, first))
	previous := insert(2*time.Second, first, second)
	insert(time.Minute, added)
	check(previous)
	combined := insert(2*time.Minute, accounts...)
	check(combined)
	spotOnly := insert(3*time.Minute, accounts...)
	if _, err := pool.Exec(ctx, "DELETE FROM bifrost.current_runs WHERE batch_id=$1 AND wallet<>'spot'", spotOnly); err != nil {
		t.Fatal(err)
	}
	check(combined)
}
