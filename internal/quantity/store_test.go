package quantity_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func openStore(t *testing.T) (context.Context, *pgxpool.Pool, *quantity.Store, quantity.Scope) {
	t.Helper()
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var account string
	if err := pool.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES($1,'binance',$1::uuid::text,'synthetic quantity','2026-01-01 UTC')`, account); err != nil {
		t.Fatal(err)
	}
	return ctx, pool, quantity.NewStore(pool), quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}
}

func complete(id string, at time.Time) quantity.Observation {
	observed := at.Add(time.Second)
	return quantity.Observation{Attempt: quantity.Attempt{ID: id, TargetAt: at, ObservedAt: &observed, State: quantity.Complete}}
}

var testDate = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

func TestFirstQuantityConfirmation(t *testing.T) {
	ctx, _, store, scope := openStore(t)
	at := testDate
	id := "11111111-0000-4000-8000-000000000001"
	observation := complete(id, at)
	btc := quantity.Identity{Key: "BTC", Asset: "BTC", Unit: "BTC"}
	observation.Holdings = []quantity.Holding{
		{Identity: btc, Quantity: decimal.RequireFromString("2.000000000000000001")},
	}
	if err := store.Record(ctx, scope, observation); err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) quantity.WalletState {
		t.Helper()
		state, err := store.At(ctx, scope, at)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	if before := read(at.Add(-time.Second)); before.Latest != nil || before.Confirmed != nil {
		t.Fatalf("quantity before first target: %+v", before)
	}
	state := read(at)
	if state.Latest == nil || state.Confirmed == nil || len(state.Confirmed.Versions) != 1 ||
		!state.Confirmed.Observation.ObservedAt.Equal(*observation.ObservedAt) {
		t.Fatalf("first confirmation: %+v", state)
	}
	version := state.Confirmed.Versions[0]
	if version.Identity != btc || !version.Present || version.ObservationID != id ||
		version.Quantity.String() != "2.000000000000000001" {
		t.Fatalf("first version: %+v", version)
	}
}

func TestQuantityConfirmationHistory(t *testing.T) {
	ctx, pool, store, scope := openStore(t)
	first := complete("11111111-0000-4000-8000-000000000001", testDate)
	for i := range 100 {
		key := fmt.Sprintf("flexible:F%03d", i)
		first.Holdings = append(first.Holdings, quantity.Holding{
			Identity: quantity.Identity{Key: key, Asset: "BTC", Unit: "BTC"},
			Quantity: decimal.NewFromInt(2),
		})
	}
	first.Facts.Components = map[string]map[string]string{"flexible:F000": {"locked": "1"}}
	at := func(slot int) time.Time { return testDate.Add(time.Duration(slot) * 15 * time.Minute) }
	second := complete("11111111-0000-4000-8000-000000000002", at(1))
	second.Holdings = append([]quantity.Holding(nil), first.Holdings...)
	second.Holdings[0].Quantity = decimal.NewFromInt(3)
	unchanged := complete("11111111-0000-4000-8000-000000000003", at(2))
	unchanged.Holdings = second.Holdings
	unchanged.Facts.Components = map[string]map[string]string{"flexible:F000": {"locked": "0.25"}}
	unchanged.Facts.Mode = "synthetic-equity"
	unchanged.Facts.Positions = []collection.Position{{Symbol: "BTC-PERP", Quantity: "1.5", Unrealized: "0.125"}}
	partial := quantity.Observation{Attempt: quantity.Attempt{
		ID: "11111111-0000-4000-8000-000000000004", TargetAt: at(3), State: quantity.Partial, Reason: "synthetic missing page",
	}}
	timeout := quantity.Observation{Attempt: quantity.Attempt{
		ID: "11111111-0000-4000-8000-000000000005", TargetAt: at(4), State: quantity.Failed, Reason: "synthetic timeout",
	}}
	denied := quantity.Observation{Attempt: quantity.Attempt{
		ID: "11111111-0000-4000-8000-000000000006", TargetAt: at(5), State: quantity.Failed, Reason: "synthetic permissions",
	}}
	cleared := complete("11111111-0000-4000-8000-000000000007", at(6))
	reconfirmedEmpty := complete("11111111-0000-4000-8000-000000000008", at(7))
	for _, obs := range []quantity.Observation{first, second, unchanged, partial, timeout, denied, cleared, reconfirmedEmpty, unchanged} {
		if err := store.Record(ctx, scope, obs); err != nil {
			t.Fatalf("record %s: %v", obs.ID, err)
		}
	}
	read := func(slot int) quantity.WalletState {
		t.Helper()
		state, err := store.At(ctx, scope, at(slot))
		if err != nil {
			t.Fatal(err)
		}
		if state.Latest == nil || state.Confirmed == nil || len(state.Confirmed.Versions) != 100 {
			t.Fatalf("slot %d must have all 100 versions: %+v", slot, state)
		}
		return state
	}
	history := read(0)
	if history.Latest.ID != first.ID || !history.Confirmed.Observation.ObservedAt.Equal(*first.ObservedAt) ||
		history.Confirmed.Facts.Components["flexible:F000"]["locked"] != "1" {
		t.Fatal("later confirmations rewrote the historic confirmation or facts")
	}
	for _, slot := range []int{1, 2} {
		state := read(slot)
		for _, version := range state.Confirmed.Versions {
			if version.Key == "flexible:F000" {
				if version.ObservationID != second.ID || version.Quantity.String() != "3" {
					t.Fatalf("changed version: %+v", version)
				}
			} else if version.ObservationID != first.ID || version.Quantity.String() != "2" {
				t.Fatalf("unchanged version was replaced: %+v", version)
			}
		}
	}
	for i, attempt := range []quantity.Observation{partial, timeout, denied} {
		state := read(3 + i)
		if state.Latest.ID != attempt.ID || state.Latest.Reason != attempt.Reason || state.Latest.State != attempt.State ||
			state.Confirmed.Observation.ID != unchanged.ID || !state.Confirmed.Observation.ObservedAt.Equal(*unchanged.ObservedAt) ||
			state.Confirmed.Facts.Components["flexible:F000"]["locked"] != "0.25" ||
			state.Confirmed.Facts.Mode != "synthetic-equity" || len(state.Confirmed.Facts.Positions) != 1 ||
			state.Confirmed.Facts.Positions[0].Unrealized != "0.125" {
			t.Fatalf("failed attempt overrode confirmed quantities or raw facts: %+v", state)
		}
		for _, version := range state.Confirmed.Versions {
			if !version.Present {
				t.Fatalf("unconfirmed disappearance: %+v", version)
			}
		}
	}
	empty := read(7)
	for _, version := range empty.Confirmed.Versions {
		if version.Present || !version.Quantity.IsZero() || version.ObservationID != cleared.ID {
			t.Fatalf("expected the zero version from the first clear: %+v", version)
		}
	}
	if empty.Confirmed.Observation.ID != reconfirmedEmpty.ID {
		t.Fatal("empty wallet retry lost later confirmation")
	}
	var initial, delta, confirmed, tombstones, total int
	err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE o.observation_id=$3),
		count(*) FILTER (WHERE o.observation_id=$4), count(*) FILTER (WHERE o.observation_id=$5),
		count(*) FILTER (WHERE o.observation_id=$6), count(*)
		FROM bifrost.quantity_versions v JOIN bifrost.quantity_observations o ON o.id=v.observation_seq
		WHERE v.account_id=$1 AND v.wallet=$2`, scope.AccountID, scope.Wallet,
		first.ID, second.ID, unchanged.ID, cleared.ID).Scan(&initial, &delta, &confirmed, &tombstones, &total)
	if err != nil || initial != 100 || delta != 1 || confirmed != 0 || tombstones != 100 || total != 201 {
		t.Fatalf("expected 100 baselines, 1 change, 0 duplicates and 100 clears, got %d/%d/%d/%d (%d total): %v",
			initial, delta, confirmed, tombstones, total, err)
	}
}

func TestQuantityIdentityAndScopeIsolation(t *testing.T) {
	ctx, pool, store, scope := openStore(t)
	first := complete("11111111-0000-4000-8000-000000000001", testDate)
	first.Holdings = []quantity.Holding{
		{Identity: quantity.Identity{Key: "flexible:F1", Asset: "BTC", Unit: "BTC"}, Quantity: decimal.NewFromInt(2)},
		{Identity: quantity.Identity{Key: "fixed:F1", Asset: "BTC", Unit: "BTC"}, Quantity: decimal.NewFromInt(3)},
		{Identity: quantity.Identity{Key: "flexible:F1", Asset: "BTC", Unit: "contracts"}, Quantity: decimal.NewFromInt(5)},
	}
	if err := store.Record(ctx, scope, first); err != nil {
		t.Fatal(err)
	}
	second := complete("11111111-0000-4000-8000-000000000002", testDate.Add(15*time.Minute))
	second.Holdings = first.Holdings[1:]
	if err := store.Record(ctx, scope, second); err != nil {
		t.Fatal(err)
	}
	state, err := store.At(ctx, scope, second.TargetAt)
	if err != nil || state.Confirmed == nil || len(state.Confirmed.Versions) != 3 {
		t.Fatalf("isolated identities: %+v, %v", state, err)
	}
	for _, version := range state.Confirmed.Versions {
		switch version.Identity {
		case first.Holdings[0].Identity:
			if version.Present || version.ObservationID != second.ID || !version.Quantity.IsZero() {
				t.Fatalf("lost removal: %+v", version)
			}
		case first.Holdings[1].Identity, first.Holdings[2].Identity:
			if !version.Present || version.ObservationID != first.ID {
				t.Fatalf("source identity crossed: %+v", version)
			}
		default:
			t.Fatalf("unexpected identity: %+v", version)
		}
	}
	var otherAccount string
	if err := pool.QueryRow(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES(gen_random_uuid(),'binance',gen_random_uuid()::text,'synthetic peer','2026-01-01 UTC') RETURNING id::text`).Scan(&otherAccount); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []quantity.Scope{
		{AccountID: otherAccount, Provider: scope.Provider, Wallet: scope.Wallet},
		{AccountID: scope.AccountID, Provider: scope.Provider, Wallet: "funding"},
	} {
		denied := quantity.Observation{Attempt: quantity.Attempt{ID: first.ID, TargetAt: first.TargetAt, State: quantity.Failed, Reason: "synthetic permissions"}}
		if err := store.Record(ctx, peer, denied); err != nil {
			t.Fatal(err)
		}
		got, err := store.At(ctx, peer, second.TargetAt)
		if err != nil || got.Latest == nil || got.Latest.State != quantity.Failed || got.Confirmed != nil {
			t.Fatalf("first failure should remain unknown in its own scope: %+v, %v", got, err)
		}
		empty := complete(second.ID, second.TargetAt)
		if err := store.Record(ctx, peer, empty); err != nil {
			t.Fatal(err)
		}
		got, err = store.At(ctx, peer, second.TargetAt)
		if err != nil || got.Confirmed == nil || len(got.Confirmed.Versions) != 0 {
			t.Fatalf("first complete empty wallet: %+v, %v", got, err)
		}
	}
	wrongProvider := scope
	wrongProvider.Provider = "okx"
	if err := store.Record(ctx, wrongProvider, first); err == nil {
		t.Fatal("accepted quantity for a different provider")
	}
	got, err := store.At(ctx, wrongProvider, second.TargetAt)
	if err != nil || got.Latest != nil || got.Confirmed != nil {
		t.Fatalf("provider crossed: %+v, %v", got, err)
	}
}

func TestQuantityWriteFailureRollsBackOnlyItsWallet(t *testing.T) {
	ctx, pool, store, scope := openStore(t)
	first := complete("11111111-0000-4000-8000-000000000001", testDate)
	first.Holdings = []quantity.Holding{{Identity: quantity.Identity{Key: "BTC", Asset: "BTC"}, Quantity: decimal.NewFromInt(2)}}
	if err := store.Record(ctx, scope, first); err != nil {
		t.Fatal(err)
	}
	failed := complete("11111111-0000-4000-8000-000000000002", testDate.Add(15*time.Minute))
	failed.Holdings = []quantity.Holding{
		{Identity: first.Holdings[0].Identity, Quantity: decimal.NewFromInt(3)},
		// PostgreSQL numeric supports at most 131072 digits before the decimal point.
		{Identity: quantity.Identity{Key: "synthetic-overflow", Asset: "X"}, Quantity: decimal.New(1, 131072)},
	}
	funding := scope
	funding.Wallet = "funding"
	sibling := complete(failed.ID, failed.TargetAt)
	sibling.Holdings = first.Holdings
	siblingResult := make(chan error, 1)
	go func() { siblingResult <- store.Record(ctx, funding, sibling) }()
	err := store.Record(ctx, scope, failed)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "22003" {
		t.Fatalf("expected a database numeric overflow, got %v", err)
	}
	if err := <-siblingResult; err != nil {
		t.Fatalf("healthy sibling wallet: %v", err)
	}
	state, err := store.At(ctx, scope, failed.TargetAt)
	if err != nil || state.Latest == nil || state.Latest.ID != first.ID || state.Confirmed == nil ||
		len(state.Confirmed.Versions) != 1 || state.Confirmed.Versions[0].Quantity.String() != "2" {
		t.Fatalf("failed write leaked a confirmation or quantity: %+v, %v", state, err)
	}
	peer, err := store.At(ctx, funding, failed.TargetAt)
	if err != nil || peer.Confirmed == nil || peer.Confirmed.Observation.ID != sibling.ID ||
		len(peer.Confirmed.Versions) != 1 || peer.Confirmed.Versions[0].Quantity.String() != "2" {
		t.Fatalf("sibling write lost: %+v, %v", peer, err)
	}

	retry := failed
	retry.Holdings = failed.Holdings[:1]
	retryResults := make(chan error, 2)
	for range 2 {
		go func() { retryResults <- store.Record(ctx, scope, retry) }()
	}
	for range 2 {
		if err := <-retryResults; err != nil {
			t.Fatalf("retry of rolled-back observation: %v", err)
		}
	}
	state, err = store.At(ctx, scope, retry.TargetAt)
	if err != nil || state.Confirmed == nil || state.Confirmed.Observation.ID != retry.ID ||
		len(state.Confirmed.Versions) != 1 || state.Confirmed.Versions[0].Quantity.String() != "3" {
		t.Fatalf("retry result: %+v, %v", state, err)
	}
	// 数量版本的物理粒度也是迁移验收项。
	var attempts, versions int
	err = pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM bifrost.quantity_observations WHERE account_id=$1 AND wallet=$2),
		(SELECT count(*) FROM bifrost.quantity_versions WHERE account_id=$1 AND wallet=$2)`, scope.AccountID, scope.Wallet).Scan(&attempts, &versions)
	if err != nil || attempts != 2 || versions != 2 {
		t.Fatalf("expected only baseline and retry, got %d attempts and %d versions: %v", attempts, versions, err)
	}
	late := complete("11111111-0000-4000-8000-000000000003", first.TargetAt.Add(time.Minute))
	late.Holdings = first.Holdings
	if err := store.Record(ctx, scope, late); !errors.Is(err, quantity.ErrOutOfOrder) {
		t.Fatalf("late write should be rejected: %v", err)
	}
}
