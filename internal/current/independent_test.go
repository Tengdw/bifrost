package current

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestRefreshCommitsQuantityWhilePricesAreBlocked(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); pool.Close() }()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	account := uuid()
	if _, err := pool.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'independent test',now()-interval '1 minute')", account, account); err != nil {
		t.Fatal(err)
	}
	asset := "SYNTH-" + account
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{
			{Wallet: "spot", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)},
		}}, nil
	})
	svc.Validate = func(context.Context, string) error { return nil }
	entered, release := make(chan struct{}), make(chan struct{})
	svc.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}
	svc.EnableIndependentSnapshots(nil)
	post := httptest.NewRequest(http.MethodPost, "/api/v1/refresh", strings.NewReader(`{"accountIds":["`+account+`"],"wallets":["spot"]}`))
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, post)
	var tasks []Task
	if err := json.Unmarshal(rec.Body.Bytes(), &tasks); rec.Code != 202 || err != nil || len(tasks) != 1 {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("price task did not start")
	}
	store := quantity.NewStore(pool)
	for {
		state, err := store.At(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if state.Confirmed != nil {
			if len(state.Confirmed.Versions) != 1 || state.Confirmed.Versions[0].Quantity.String() != "2" {
				t.Fatalf("wrong confirmed snapshot: %+v", state.Confirmed)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal("quantity waited for prices")
		}
		time.Sleep(10 * time.Millisecond)
	}
	read := func() collectionObservations { return readObservationAPI(t, svc, tasks[0].Batch) }
	priceOf := func(result collectionObservations) priceObservationStatus {
		for _, price := range result.Prices {
			if price.Instrument == "crypto:"+asset {
				return price
			}
		}
		return priceObservationStatus{}
	}
	running := read()
	if len(running.Quantities) != 1 || running.Quantities[0].State != "complete" ||
		running.Quantities[0].DurationMS == nil || priceOf(running).State != "running" ||
		running.TargetAt == nil || !running.TargetAt.Equal(*tasks[0].TargetAt) {
		t.Fatalf("independent running status: %+v", running)
	}
	close(release)
	eventually(t, ctx, "price failure did not settle", func() bool {
		price := priceOf(read())
		return price.State == "failed" && price.DurationMS != nil &&
			price.Reason != nil && *price.Reason == "price_source_failed"
	})
}

type syntheticEquitySource func(context.Context, string, time.Time) (collection.Quote, bool)

func (f syntheticEquitySource) LiveQuote(ctx context.Context, symbol string, at time.Time) (collection.Quote, bool, error) {
	q, ok := f(ctx, symbol, at)
	return q, ok, nil
}

func readObservationAPI(t *testing.T, svc *Service, batch string) collectionObservations {
	t.Helper()
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/sync/"+batch+"/observations", nil))
	var result collectionObservations
	if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != 200 || err != nil {
		t.Fatalf("independent status: %d %s", rec.Code, rec.Body)
	}
	return result
}

func eventually(t *testing.T, ctx context.Context, reason string, ready func() bool) {
	t.Helper()
	for ctx.Err() == nil {
		if ready() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(reason)
}

func TestIndependentSchedulerSharesSlotAndReusesWallets(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); pool.Close() }()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	failedAccount, changingAccount := uuid(), uuid()
	for _, id := range []string{failedAccount, changingAccount} {
		if _, err := pool.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'slot test',now()-interval '4 hours')", id, id); err != nil {
			t.Fatal(err)
		}
	}

	slot := time.Now().In(beijing).Add(-time.Hour).Truncate(collectionInterval)
	if slot.Equal(dayStart(slot)) {
		slot = slot.Add(-collectionInterval)
	}
	oldSymbol, newSymbol := "OLD-"+failedAccount, "NEW-"+changingAccount
	item := func(wallet, symbol string) holdings.Item {
		return holdings.Item{Wallet: wallet, Key: symbol, Asset: "EQ_" + symbol, Symbol: &symbol,
			Class: "us_equity", Quantity: decimal.NewFromInt(2)}
	}
	lastAt := slot.Add(-time.Minute)
	emptySymbol := ""
	if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: failedAccount, Provider: "binance", Wallet: "spot"},
		quantity.Observation{Attempt: quantity.Attempt{ID: uuid(), TargetAt: slot.Add(-collectionInterval),
			State: quantity.Complete, ObservedAt: &lastAt}, Holdings: []quantity.Holding{{
			Identity: quantity.Identity{Key: oldSymbol, Asset: "EQ_" + oldSymbol},
			Class:    "us_equity", Symbol: &emptySymbol, Quantity: decimal.NewFromInt(2),
		}}}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	quoted := make(chan string, 10)
	var balanceCalls atomic.Int64
	var clock atomic.Int64
	clock.Store(slot.Add(time.Minute).UnixNano())
	svc := NewService(ctx, pool, func(ctx context.Context, id, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		balanceCalls.Add(1)
		if id == failedAccount {
			return collection.Result{}, errors.New("synthetic failure")
		}
		select {
		case <-release:
		case <-ctx.Done():
			return collection.Result{}, ctx.Err()
		}
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{item(wallet, newSymbol)}}, nil
	})
	svc.now = func() time.Time { return time.Unix(0, clock.Load()).In(beijing) }
	svc.LookupAccount = func(_ context.Context, id string) (AccountMetadata, error) {
		wallets := []string{"spot"}
		if id == changingAccount {
			wallets = append(wallets, "funding")
		}
		return AccountMetadata{Provider: "binance", Scopes: wallets}, nil
	}
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{failedAccount, changingAccount}, nil }
	validated := make(chan struct{}, 2)
	svc.Validate = func(context.Context, string) error { validated <- struct{}{}; return nil }
	svc.EnableIndependentSnapshots(syntheticEquitySource(func(_ context.Context, symbol string, at time.Time) (collection.Quote, bool) {
		quoted <- symbol
		return collection.Quote{Price: decimal.NewFromInt(11), Path: symbol + "/USD", Source: "synthetic",
			PricedAt: at.Add(-time.Second), ReceivedAt: at, MarketOpen: true, ValidBefore: at.Add(time.Minute)}, true
	}))
	if err := svc.StartScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-quoted:
		if got != oldSymbol {
			t.Fatalf("priced %s before the new wallet was available", got)
		}
	case <-ctx.Done():
		t.Fatal("failed wallet blocked pricing of existing holdings")
	}
	svc.CollectBound(changingAccount)
	manual, err := svc.Refresh(ctx, []string{changingAccount}, nil)
	if err != nil || len(manual) != 2 {
		t.Fatalf("manual refresh: %+v, %v", manual, err)
	}
	for _, task := range manual {
		if task.State != "already_running" || !task.TargetAt.Equal(slot) || task.Batch != manual[0].Batch {
			t.Fatalf("did not reuse scheduled wallet: %+v", task)
		}
	}
	for range 2 {
		select {
		case <-validated:
		case <-ctx.Done():
			t.Fatal("binding refresh was not triggered")
		}
	}
	batch := manual[0].Batch
	running := readObservationAPI(t, svc, batch)
	if len(running.ExpectedScopes) != 2 || len(running.ExpectedScopes[changingAccount].Scopes) != 2 || !running.TargetAt.Equal(slot) {
		t.Fatalf("wrong scheduled scope or target: %+v", running)
	}
	var lockPID int32
	if err := pool.QueryRow(ctx, `SELECT pid FROM pg_locks WHERE locktype='advisory' AND objid=$1::oid
		AND database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND granted`, scheduleLockID).Scan(&lockPID); err != nil {
		t.Fatal(err)
	}
	var terminated bool
	if err := pool.QueryRow(ctx, "SELECT pg_terminate_backend($1, 2000)", lockPID).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("disconnect scheduler: %v %v", terminated, err)
	}
	holder, err := svc.acquireSchedulerLock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Close(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, "scheduler did not reacquire the lock", func() bool {
		var acquired bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks
			WHERE locktype='advisory' AND objid=$1::oid AND pid<>$2 AND granted
			AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`, scheduleLockID, lockPID).Scan(&acquired); err != nil {
			t.Fatal(err)
		}
		return acquired
	})
	close(release)

	for _, target := range []time.Time{slot, slot.Add(collectionInterval)} {
		clock.Store(target.Add(time.Minute).UnixNano())
		for _, symbol := range []string{oldSymbol, newSymbol} {
			key := priceobservations.Key{Instrument: item("spot", symbol).InstrumentKey("binance"), Scope: priceobservations.Shared}
			eventually(t, ctx, "missing same-slot quote for "+symbol, func() bool {
				obs, err := priceobservations.NewStore(pool).LatestQuote(ctx, key, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				return obs != nil && obs.TargetAt.Equal(target) && obs.Quote.Price.String() == "11"
			})
		}
	}
	if err := svc.collectPeriod(ctx, slot.Add(collectionInterval), svc.now()); err != nil {
		t.Fatal(err)
	}
	if calls := balanceCalls.Load(); calls != 6 {
		t.Fatalf("wallet reads across two scheduled slots = %d, want 6", calls)
	}
	if calls := len(quoted); calls != 3 {
		t.Fatalf("extra new-symbol requests or missing next-slot prices, remaining calls = %d", calls)
	}
}

func TestIndependentStartupRecoversInterruptedTasksWithAutomaticSyncDisabled(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); pool.Close() }()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	account, batch := uuid(), uuid()
	spot := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}
	slot := time.Now().UTC().Truncate(collectionInterval)
	at := time.Now().UTC()
	scopes := scopePlan{account: {Provider: "binance", Scopes: []string{"spot", "funding"}}}
	instrument := "crypto:RESTART-" + account
	seeds := []struct {
		query string
		args  []any
	}{
		{"INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'restart test',now()-interval '1 day')", []any{account, account}},
		{"INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes,target_at) VALUES($1,$2,$3,$4,$5)", []any{batch, at, jsonList([]string{account}), scopes, slot}},
		{"INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,quantity_started_at) VALUES($1,$2,'spot','running',$3),($1,$2,'funding','running',$3)", []any{batch, account, at}},
		{"INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state) VALUES($1,$2,$3,'running')", []any{slot, instrument, at}},
	}
	for _, seed := range seeds {
		if _, err := pool.Exec(ctx, seed.query, seed.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := quantity.NewStore(pool).Record(ctx, spot, quantity.Observation{Attempt: quantity.Attempt{
		ID: batch, TargetAt: slot, State: quantity.Complete, StartedAt: &at, FinishedAt: &at, ObservedAt: &at,
	}}); err != nil {
		t.Fatal(err)
	}

	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now().UTC(), Complete: true}, nil
	})
	svc.EnableIndependentSnapshots(nil)
	auto := make(chan struct{}, 1)
	svc.AllAccounts = func(context.Context) ([]string, error) { auto <- struct{}{}; return []string{account}, nil }
	svc.Validate = func(context.Context, string) error { return nil }
	if err := svc.StartScheduler(ctx, false); err != nil {
		t.Fatal(err)
	}
	if another, err := svc.acquireSchedulerLock(ctx); err == nil {
		another.Close(ctx)
		t.Fatal("disabled automatic sync did not retain the single-instance lock")
	}
	recovered := readObservationAPI(t, svc, batch)
	if len(recovered.Quantities) != 2 || recovered.Quantities[0].State != "interrupted" ||
		recovered.Quantities[0].DurationMS == nil || recovered.Quantities[1].State != "complete" {
		t.Fatalf("restart lost or mislabeled quantity results: %+v", recovered.Quantities)
	}
	var priceRecovered bool
	for _, p := range recovered.Prices {
		if p.Instrument == instrument {
			priceRecovered = p.State == "interrupted" && p.Reason != nil && *p.Reason == "service_restarted" && p.DurationMS != nil
		}
	}
	if !priceRecovered {
		t.Fatalf("restart did not mark pending price interrupted: %+v", recovered.Prices)
	}
	manual, err := svc.Refresh(ctx, []string{account}, []string{"funding"})
	if err != nil || len(manual) != 1 || manual[0].State != "started" {
		t.Fatalf("manual refresh with automatic disabled: %+v %v", manual, err)
	}
	eventually(t, ctx, "manual refresh did not finish", func() bool {
		return readObservationAPI(t, svc, manual[0].Batch).Quantities[0].State == "complete"
	})
	select {
	case <-auto:
		t.Fatal("automatic sync ran while disabled")
	default:
	}
}
