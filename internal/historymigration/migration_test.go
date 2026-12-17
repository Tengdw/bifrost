package historymigration_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/current"
	"bifrost/internal/historymigration"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInterruptedMigrationResumesIntoLaterObservations(t *testing.T) {
	ctx, pool := openMigrationDB(t)

	var account, first, second, live, later string
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text,
		gen_random_uuid()::text,gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&account, &first, &second, &live, &later); err != nil {
		t.Fatal(err)
	}
	mustExec := func(statement string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	end := at.Add(15 * time.Minute)
	mustExec(`INSERT INTO bifrost.accounts(id,provider,external_account_id,alias)
		VALUES($1,'binance',$1::uuid::text,'synthetic migration')`, account)
	for _, b := range []struct {
		id string
		at time.Time
	}{{first, at}, {second, end}} {
		mustExec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
			VALUES($1,$2,jsonb_build_array($3::text),jsonb_build_object($3::text,
			jsonb_build_object('provider','binance','scopes',jsonb_build_array('spot'))))`, b.id, b.at, account)
		mustExec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,payload,quantity_complete)
			VALUES($1,$2,'spot','succeeded',$3,jsonb_build_object('ObservedAt',$3::timestamptz,'Complete',true),true)`,
			b.id, account, b.at.Add(time.Second))
	}
	mustExec(`INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd,usd_value,quote_info)
		VALUES($1,$2,'spot','BTC','BTC','other',2,90000,180000,
			jsonb_build_object('source','synthetic','path','BTC/USD','pricedAt',$3::timestamptz))`, first, account, at)
	liveAt := at.Add(time.Minute)
	mustExec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes,target_at)
		VALUES($1,$2,jsonb_build_array($3::text),jsonb_build_object($3::text,
		jsonb_build_object('provider','binance','scopes',jsonb_build_array('spot'))),$4)`,
		live, liveAt, account, liveAt.Truncate(15*time.Minute))
	mustExec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,payload,quantity_complete)
		VALUES($1,$2,'spot','succeeded',$3,jsonb_build_object('ObservedAt',$3::timestamptz,'Complete',true),true)`,
		live, account, liveAt)

	store := historymigration.New(pool)
	stopped := errors.New("synthetic interruption after first commit")
	_, err := store.Migrate(ctx, end, 0, func(ref historymigration.BatchRef) error {
		if ref.ID == first {
			return stopped
		}
		return nil
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("expected interruption, got %v", err)
	}

	q := quantity.NewStore(pool)
	scope := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}
	laterAt := end.Add(time.Minute)
	if err := q.Record(ctx, scope, quantity.Observation{Attempt: quantity.Attempt{
		ID: later, State: quantity.Complete, TargetAt: laterAt, ObservedAt: &laterAt,
	}}); err != nil {
		t.Fatal(err)
	}
	var resumed []string
	if _, err := store.Migrate(ctx, end, 0, func(ref historymigration.BatchRef) error {
		if ref.ID == first || ref.ID == second || ref.ID == live {
			resumed = append(resumed, ref.ID)
		}
		return nil
	}); err != nil || len(resumed) != 1 || resumed[0] != second {
		t.Fatalf("resume converted %v: %v", resumed, err)
	}
	if n, err := store.Migrate(ctx, end, 0, nil); err != nil || n != 0 {
		t.Fatalf("replay converted %d: %v", n, err)
	}
	var findings []historymigration.Finding
	verified, err := store.Verify(ctx, end, func(f historymigration.Finding) error {
		if f.BatchRef.ID == first || f.BatchRef.ID == second || f.BatchRef.ID == live {
			findings = append(findings, f)
		}
		return nil
	})
	if err != nil || len(findings) != 0 {
		t.Fatalf("migration verification: %+v, findings %+v: %v", verified, findings, err)
	}
	got, err := q.At(ctx, scope, end)
	if err != nil || got.Confirmed == nil || got.Confirmed.Observation.ID != second ||
		len(got.Confirmed.Versions) != 1 || got.Confirmed.Versions[0].Present {
		t.Fatalf("historical clearing: %+v, %v", got.Confirmed, err)
	}
	old, err := current.NewService(ctx, pool, nil).Load(ctx, first, []string{account})
	if err != nil || len(old.Runs) != 1 || len(old.Runs[0].Result.Items) != 1 ||
		old.Runs[0].Result.Items[0].Value().String() != "180000" {
		t.Fatalf("existing read after conversion: %+v, %v", old, err)
	}
}

func openMigrationDB(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires the isolated PostgreSQL fixture database")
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
	return ctx, pool
}

func TestMigrationReconcilesSharedPricesFailuresAndOriginalHistory(t *testing.T) {
	ctx, pool := openMigrationDB(t)
	mustExec := func(statement string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	var a, b, c, origin, conflicting, resumed string
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text,gen_random_uuid()::text,
		gen_random_uuid()::text,gen_random_uuid()::text,gen_random_uuid()::text`).
		Scan(&a, &b, &c, &origin, &conflicting, &resumed); err != nil {
		t.Fatal(err)
	}
	if origin > conflicting {
		origin, conflicting = conflicting, origin
	}
	asset := "FIXTURE" + a[:8]
	at := time.Date(2020, 9, 17, 15, 30, 0, 0, time.UTC)
	estimatedAt := at.Add(15 * time.Minute)
	resumedAt := at.Add(45 * time.Minute)
	for _, account := range []string{a, b, c} {
		mustExec(`INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,'binance',$1::uuid::text,'synthetic history','2020-09-01 UTC')`, account)
	}
	insertBatch := func(id string, stamp time.Time, plan map[string]current.AccountMetadata, accounts ...string) {
		t.Helper()
		mustExec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
			VALUES($1,$2,$3,$4)`, id, stamp, accounts, plan)
	}
	spot := current.AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}
	insertBatch(origin, at, map[string]current.AccountMetadata{a: spot, b: spot}, a, b)
	insertBatch(conflicting, at, map[string]current.AccountMetadata{c: spot}, c)
	insertBatch(resumed, resumedAt, map[string]current.AccountMetadata{a: spot, b: {
		Provider: "binance", Scopes: []string{"spot", "earn", "usdm", "funding"},
	}}, a, b)
	valid := func(id, owner string, stamp time.Time, mark, price string) {
		t.Helper()
		mustExec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,payload,quantity_complete)
			VALUES($1,$2,'spot','succeeded',$3,jsonb_build_object('Complete',true,'Components',
				jsonb_build_object('reference',jsonb_build_object('officialUsd','42'))),true)`, id, owner, stamp)
		mustExec(`INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,
			quantity,price_usd,usd_value,quote_info,quantity_unit)
			VALUES($1,$2,'spot',$3,$3,'other',2,$4::text::numeric,2*$4::text::numeric,
				jsonb_build_object('source',$5::text,'path','synthetic USD','pricedAt',$6::timestamptz),$3)`,
			id, owner, asset, price, mark, stamp)
	}
	valid(origin, a, at, "synthetic shared", "10")
	valid(origin, b, at, "synthetic shared", "10")
	valid(conflicting, c, at, "synthetic conflict", "11")
	valid(resumed, a, resumedAt, "synthetic shared", "15")

	mustExec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,reason,observed_at,payload)
		VALUES($1,$2,'spot','partial','missing original price',$3,
			jsonb_build_object('Reasons',jsonb_build_array($4::text))),
		($1,$2,'earn','failed','synthetic timeout',NULL,NULL),
		($1,$2,'usdm','interrupted','synthetic restart',NULL,NULL)`, resumed, b, resumedAt, asset+" 缺少合格 USD 报价")
	mustExec(`INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,quantity_unit)
		VALUES($1,$2,'spot',$3,$3,'other',3,$3)`, resumed, b, asset)
	mustExec(`INSERT INTO bifrost.historical_estimates VALUES
		($1,$2,$3,$4,'spot',$5,$5,2,12,24,'synthetic original','synthetic close')`,
		estimatedAt, origin, resumed, a, asset)
	mustExec(`INSERT INTO bifrost.historical_estimates VALUES
		($1,$2,$3,$4,'spot',$5,$5,2,12,24,'synthetic original','synthetic close')`,
		estimatedAt, origin, resumed, b, asset)

	oldCalendar := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		current.NewService(ctx, pool, nil).Handler().ServeHTTP(w,
			httptest.NewRequest("GET", "/api/v1/calendar/2020-09-17?accountIds="+a, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"closingUsd":"24"`) ||
			!strings.Contains(w.Body.String(), `"closingEstimatedAt":`) {
			t.Fatalf("old calendar response: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	baseline := oldCalendar()
	store := historymigration.New(pool)
	if _, err := store.Migrate(ctx, resumedAt, 0, nil); err != nil {
		t.Fatal(err)
	}
	if got := oldCalendar(); got != baseline {
		t.Fatalf("old calendar changed after conversion: %s", got)
	}
	w := httptest.NewRecorder()
	current.NewService(ctx, pool, nil).Handler().ServeHTTP(w,
		httptest.NewRequest("GET", "/api/v1/valuation?accountIds="+a+"&targetAt="+at.Format(time.RFC3339), nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"availableTotalUsd":"20"`) {
		t.Fatalf("valuation reads migrated quantity and price: %d %s", w.Code, w.Body)
	}
	key := priceobservations.Key{Instrument: "crypto:" + asset, Scope: priceobservations.Shared}
	prices := priceobservations.NewStore(pool)
	q, err := prices.QuoteAtTarget(ctx, key, at)
	if err != nil || q == nil || q.Quote.Price.String() != "10" || q.Quote.Source != "synthetic shared" {
		t.Fatalf("shared quotation: %+v, %v", q, err)
	}
	failure, err := prices.LatestFailure(ctx, key, resumedAt)
	if err != nil || failure == nil || failure.Reason != priceobservations.LegacyMissingUSD || !failure.AttemptedAt.IsZero() {
		t.Fatalf("old missing price evidence: %+v, %v", failure, err)
	}

	scope := quantity.Scope{AccountID: b, Provider: "binance", Wallet: "spot"}
	state, err := quantity.NewStore(pool).At(ctx, scope, resumedAt)
	if err != nil || state.Confirmed == nil || state.Confirmed.Observation.ID != resumed ||
		len(state.Confirmed.Versions) != 1 || state.Confirmed.Versions[0].Quantity.String() != "3" {
		t.Fatalf("pure missing price kept the confirmed quantity: %+v, %v", state.Confirmed, err)
	}
	var conflict, delta, unknown, unobserved bool
	_, err = store.Verify(ctx, resumedAt, func(f historymigration.Finding) error {
		switch {
		case f.ID == conflicting && f.AccountID == c && f.Instrument == key.Instrument:
			conflict = conflict || f.Code == "quote_conflict"
			delta = delta || (f.Code == "observed_amount_mismatch" && f.OriginalUSD == "22" && f.ConvertedUSD == "20")
		case f.ID == resumed && f.AccountID == b:
			unknown = unknown || f.Code == "quote_basis_unknown"
			unobserved = unobserved || (f.Code == "scope_unobserved" && f.Wallet == "funding")
		}
		return nil
	})
	if err != nil || !conflict || !delta || !unknown || !unobserved {
		t.Fatalf("report conflict=%t amount=%t unknown=%t unobserved=%t: %v", conflict, delta, unknown, unobserved, err)
	}
}
