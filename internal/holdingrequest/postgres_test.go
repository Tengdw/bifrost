package holdingrequest

import (
	"crypto/rand"
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresBansRestoresExpiredBanForSingleProbe(t *testing.T) {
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
	store := PostgresBans{Pool: pool}
	scope := "retry-test-" + rand.Text()
	defer store.ClearBan(ctx, scope)
	until := time.Now().Add(-time.Second).Truncate(time.Microsecond)
	if err := store.SaveBan(ctx, scope, until); err != nil {
		t.Fatal(err)
	}

	gate := NewGate(store)
	if err := gate.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	probe, wait := gate.claim(scope, "", time.Time{})
	if probe == nil || wait.failure != nil {
		t.Fatal("restored ban did not allow its first probe")
	}
	if next, wait := gate.claim(scope, "", time.Time{}); next != nil || wait.probe == nil {
		t.Fatal("second request bypassed the recovery probe")
	}
	if err := gate.finish(ctx, scope, "", probe, nil); err != nil {
		t.Fatal(err)
	}
	bans, err := store.LoadBans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, banned := bans[scope]; banned {
		t.Fatal("successful recovery probe did not clear the persisted ban")
	}
}
