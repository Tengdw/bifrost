package current

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/okx"
	"bifrost/internal/okxapi"
	"bifrost/internal/priceobservations"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func independentRegressionAccount(t *testing.T) (context.Context, *pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); pool.Close() })
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	account := uuid()
	if _, err := pool.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'independent regression',now()-interval '1 hour')", account, account); err != nil {
		t.Fatal(err)
	}
	return ctx, pool, account
}

func singleSpotAccount(svc *Service, account string) {
	svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
		return AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}, nil
	}
	svc.Validate = func(context.Context, string) error { return nil }
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{account}, nil }
}

func refreshSpot(t *testing.T, ctx context.Context, svc *Service, account string) Task {
	t.Helper()
	tasks, err := svc.Refresh(ctx, []string{account}, []string{"spot"})
	if err != nil || len(tasks) != 1 || tasks[0].State != "started" {
		t.Fatalf("start refresh: %+v %v", tasks, err)
	}
	return tasks[0]
}

func waitSignal(t *testing.T, ctx context.Context, signal <-chan struct{}, reason string) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal(reason)
	}
}

func TestPriceClaimRejectsResultFromDisplacedCollector(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	at := time.Now().UTC()
	symbol := "TAKEOVER-" + account
	item := holdings.Item{Wallet: "spot", Key: symbol, Asset: "EQ_" + symbol, Symbol: &symbol,
		Class: "us_equity", Quantity: decimal.NewFromInt(2)}
	service := func(price int64, entered, release chan struct{}) *Service {
		svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
			return collection.Result{ObservedAt: time.Now().UTC(), Complete: true, Items: []holdings.Item{item}}, nil
		})
		singleSpotAccount(svc, account)
		svc.now = func() time.Time { return at }
		svc.EnableIndependentSnapshots(syntheticEquitySource(func(ctx context.Context, _ string, asOf time.Time) (collection.Quote, bool) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return collection.Quote{}, false
			}
			return collection.Quote{Price: decimal.NewFromInt(price), Source: "synthetic", Path: symbol + "/USD",
				PricedAt: asOf, ReceivedAt: asOf, MarketOpen: true, ValidBefore: asOf.Add(time.Minute)}, true
		}))
		return svc
	}
	oldEntered, oldRelease := make(chan struct{}), make(chan struct{})
	newEntered, newRelease := make(chan struct{}), make(chan struct{})
	old := service(11, oldEntered, oldRelease)
	if err := old.StartScheduler(ctx, false); err != nil {
		t.Fatal(err)
	}
	oldTask := refreshSpot(t, ctx, old, account)
	waitSignal(t, ctx, oldEntered, "old quote did not start")
	var terminated bool
	if err := pool.QueryRow(ctx, `SELECT pg_terminate_backend(pid, 2000) FROM pg_locks
		WHERE locktype='advisory' AND objid=$1::oid AND granted
		  AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`, scheduleLockID).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("disconnect old collector: %v %v", terminated, err)
	}
	next := service(22, newEntered, newRelease)
	if err := next.StartScheduler(ctx, false); err != nil {
		t.Fatal(err)
	}
	refreshSpot(t, ctx, next, account)
	waitSignal(t, ctx, newEntered, "new quote did not start")
	close(oldRelease)
	// Observe the old caller settling before releasing the new quote.
	eventually(t, ctx, "old quote did not finish", func() bool {
		old.mu.Lock()
		defer old.mu.Unlock()
		return old.running[account+"/spot"] == ""
	})
	close(newRelease)
	key := priceobservations.Key{Instrument: item.InstrumentKey("binance"), Scope: priceobservations.Shared}
	eventually(t, ctx, "new claim did not settle", func() bool {
		obs, err := priceobservations.NewStore(pool).QuoteAtTarget(ctx, key, *oldTask.TargetAt)
		if err != nil {
			t.Fatal(err)
		}
		if obs == nil {
			return false
		}
		if got := obs.Quote.Price.String(); got != "22" {
			t.Fatalf("stored quote = %s, want current claim's 22", got)
		}
		return true
	})
}

func TestSchedulerCollectsAfterManualRefreshCrossesSlot(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	now := time.Now().UTC()
	slot := now.Truncate(collectionInterval)
	if slot.Equal(dayStart(slot)) {
		slot = slot.Add(-collectionInterval)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var clock atomic.Int64
	clock.Store(slot.Add(-time.Second).UnixNano())
	svc := NewService(ctx, pool, func(ctx context.Context, _, _ string, _ *collection.PriceBook) (collection.Result, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return collection.Result{}, ctx.Err()
			}
		}
		return collection.Result{ObservedAt: time.Now().UTC(), Complete: true}, nil
	})
	singleSpotAccount(svc, account)
	svc.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	svc.EnableIndependentSnapshots(nil)
	firstCheck, resume := make(chan struct{}), make(chan struct{})
	listed := make(chan struct{}, 1)
	svc.AllAccounts = func(ctx context.Context) ([]string, error) {
		if svc.now().Before(slot) {
			close(firstCheck)
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return nil, nil
		}
		select {
		case listed <- struct{}{}:
		default:
		}
		return []string{account}, nil
	}
	if err := svc.StartScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, ctx, firstCheck, "scheduler did not start")
	refreshSpot(t, ctx, svc, account)
	waitSignal(t, ctx, entered, "manual refresh did not reach the wallet")
	clock.Store(slot.Add(time.Second).UnixNano())
	close(resume)
	waitSignal(t, ctx, listed, "scheduler did not inspect the next slot")
	// Acquire the refresh mutex after the scheduler's observation attempt.
	// The wallet stays blocked until the scheduler has evaluated the slot.
	eventually(t, ctx, "scheduler did not start a next-slot check", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.independent.rounds[slot] != nil
	})
	if got := calls.Load(); got != 1 {
		t.Fatalf("wallet read concurrently across slots: %d calls", got)
	}
	close(release)
	eventually(t, ctx, "no next-slot quantity confirmation after manual refresh finished", func() bool {
		var confirmed bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bifrost.quantity_observations
			WHERE account_id=$1 AND wallet='spot' AND target_at=$2 AND state='complete')`, account, slot).Scan(&confirmed); err != nil {
			t.Fatal(err)
		}
		return confirmed
	})
	if got := calls.Load(); got != 2 {
		t.Fatalf("wallet reads = %d, want one in each slot", got)
	}
}

func TestPublicPricesRespectRoundDeadline(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "LATE-" + account
	item := holdings.Item{Wallet: "spot", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)}
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now().UTC(), Complete: true, Items: []holdings.Item{item}}, nil
	})
	singleSpotAccount(svc, account)
	svc.EnableIndependentSnapshots(nil)
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Round = 350 * time.Millisecond
	timeouts.Price = 2 * time.Second
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, nil, 4, 4))
	elapsed := make(chan time.Duration, 1)
	started := time.Now()
	svc.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		select {
		case <-ctx.Done():
		case <-time.After(700 * time.Millisecond):
		}
		elapsed <- time.Since(started)
		return syntheticSpotBook(asset, time.Now().UTC(), 10), nil
	}
	task := refreshSpot(t, ctx, svc, account)
	key := priceobservations.Key{Instrument: item.InstrumentKey("binance"), Scope: priceobservations.Shared}
	eventually(t, ctx, "price job did not settle after round deadline", func() bool {
		for _, status := range readObservationAPI(t, svc, task.Batch).Prices {
			if status.Instrument != key.Instrument || status.State == "running" {
				continue
			}
			if status.State != "failed" || status.Reason == nil || *status.Reason != "price_source_timeout" {
				t.Fatalf("late response was accepted: %+v", status)
			}
			return true
		}
		return false
	})
	if duration := <-elapsed; duration >= 650*time.Millisecond {
		t.Fatalf("public price request did not exit at the round deadline: %s", duration)
	}
	obs, err := priceobservations.NewStore(pool).QuoteAtTarget(ctx, key, *task.TargetAt)
	if err != nil || obs != nil {
		t.Fatalf("late quotation became an observed fact: %+v %v", obs, err)
	}
}

func TestFirstWalletValuationUsesLaterSameSlotPrice(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "FIRST-" + account
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now().UTC(), Complete: true, Items: []holdings.Item{
			{Wallet: "spot", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)},
		}}, nil
	})
	singleSpotAccount(svc, account)
	svc.EnableIndependentSnapshots(nil)
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		// This wallet has no previous quantities, so its price request can only
		// have been caused by the first successful wallet response.
		return syntheticSpotBook(asset, time.Now().UTC(), 10), nil
	}
	task := refreshSpot(t, ctx, svc, account)
	eventually(t, ctx, "first wallet did not settle", func() bool {
		tasks, err := svc.Status(ctx, task.Batch)
		if err != nil {
			t.Fatal(err)
		}
		return len(tasks) == 1 && tasks[0].State == "partial"
	})
	var legacy *string
	if err := pool.QueryRow(ctx, `SELECT price_usd::text FROM bifrost.current_items
		WHERE batch_id=$1 AND account_id=$2 AND wallet='spot'`, task.Batch, account).Scan(&legacy); err != nil || legacy != nil {
		t.Fatalf("later quote used by the legacy batch: %v %v", legacy, err)
	}
	query := url.Values{"basis": {"latest"}, "accountIds": {account}}
	read := func() (*string, *string) {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
		var view struct {
			StrictTotalUSD, AvailableTotalUSD *string
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
			t.Fatalf("first independently valued wallet: %d %s", rec.Code, rec.Body)
		}
		return view.StrictTotalUSD, view.AvailableTotalUSD
	}
	if _, available := read(); available == nil || *available != "20" {
		t.Fatalf("current independent valuation = %v, want 20 USD", available)
	}
	query.Set("targetAt", task.TargetAt.Format(time.RFC3339Nano))
	query.Set("asOf", time.Now().UTC().Format(time.RFC3339Nano))
	if strict, _ := read(); strict == nil || *strict != "20" {
		t.Fatalf("strict independent valuation in the first slot = %v, want 20 USD", strict)
	}
}

func syntheticSpotBook(asset string, at time.Time, price int64) *collection.PriceBook {
	fx := collection.Quote{Price: decimal.NewFromInt(1), Source: "synthetic", Path: "USDT/USD", PricedAt: at, ReceivedAt: at}
	quote := collection.Quote{Price: decimal.NewFromInt(price), Source: "synthetic", Path: asset + "/USDT", PricedAt: at, ReceivedAt: at}
	return collection.FreezePrices(nil, map[string]collection.Quote{asset: quote}, &fx)
}

func TestCarriedDistributionKeepsGettingQuotesAfterClearance(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "CARRIED-" + account
	base := time.Now().UTC().Truncate(collectionInterval).Add(-2 * collectionInterval)
	var step atomic.Int64
	svc := NewService(ctx, pool, func(_ context.Context, _, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		result := collection.Result{ObservedAt: time.Now().UTC(), Complete: true}
		if step.Load() == 0 && wallet == "spot" {
			result.Items = []holdings.Item{{Wallet: wallet, Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(1)}}
		}
		if step.Load() != 0 && wallet == "earn" {
			return collection.Result{}, context.DeadlineExceeded
		}
		return result, nil
	})
	singleSpotAccount(svc, account)
	scopes := []string{"spot", "earn"}
	svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
		return AccountMetadata{Provider: "binance", Scopes: scopes}, nil
	}
	svc.now = func() time.Time { return base.Add(time.Duration(step.Load()) * collectionInterval) }
	svc.EnableIndependentSnapshots(nil)
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		return syntheticSpotBook(asset, time.Now().UTC(), 100+10*step.Load()), nil
	}
	for i, want := range []string{"100", "110", "120"} {
		step.Store(int64(i))
		tasks, err := svc.Refresh(ctx, []string{account}, nil)
		if err != nil || len(tasks) != 2 || tasks[0].State != "started" || tasks[1].State != "started" {
			t.Fatalf("refresh %d: %+v %v", i, tasks, err)
		}
		batch := tasks[0].Batch
		eventually(t, ctx, "wallets did not settle", func() bool {
			current, err := svc.Status(ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			return len(current) == 2 && current[0].State != "running" && current[1].State != "running"
		})
		eventually(t, ctx, "retained holding did not receive the current-slot quote "+want, func() bool {
			result, err := svc.ValuationAt(ctx, valuation.Request{TargetAt: *tasks[0].TargetAt, AsOf: time.Now().UTC(),
				Scopes: []valuation.AccountScope{{AccountID: account, Provider: "binance", Wallets: scopes}}})
			if err != nil {
				t.Fatal(err)
			}
			return result.AvailableUSD != nil && result.AvailableUSD.String() == want
		})
	}
}

func TestLegacyModeQuotesBeforeFirstFastWallet(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "LEGACY-FIRST-" + account
	walletObserved := make(chan struct{})
	svc := NewService(ctx, pool, func(_ context.Context, _, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		at := time.Now().UTC()
		close(walletObserved)
		return collection.Result{Complete: true, ObservedAt: at, Items: []holdings.Item{
			{Wallet: wallet, Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)},
		}}, nil
	})
	singleSpotAccount(svc, account)
	svc.EnableIndependentSnapshots(nil)
	svc.PrefetchLegacyPrices = true
	svc.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		select {
		case <-walletObserved:
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return syntheticSpotBook(asset, time.Now().UTC(), 10), nil
	}
	task := refreshSpot(t, ctx, svc, account)
	eventually(t, ctx, "legacy first wallet did not settle", func() bool {
		status, err := svc.Status(ctx, task.Batch)
		if err != nil {
			t.Fatal(err)
		}
		if len(status) != 1 || status[0].State == "running" {
			return false
		}
		if status[0].State != "succeeded" {
			t.Fatalf("first wallet did not receive a cutoff-eligible public quote: %+v", status[0])
		}
		return true
	})
}

func TestRoundDeadlinePreservesSharedMissAndOKXFallbackTimeout(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "ROUND-" + account
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{
			{Wallet: "spot", Asset: asset, Key: asset, Class: "other", Quantity: decimal.NewFromInt(1)},
		}}, nil
	})
	if _, err := pool.Exec(ctx, "UPDATE bifrost.accounts SET provider='okx' WHERE id=$1", account); err != nil {
		t.Fatal(err)
	}
	singleSpotAccount(svc, account)
	svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
		return AccountMetadata{Provider: "okx", Scopes: []string{"spot"}}, nil
	}
	svc.EnableIndependentSnapshots(nil)
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Round = 350 * time.Millisecond
	timeouts.Price = 2 * time.Second
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, nil, 4, 4))
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		return collection.FreezeStablePrices(nil, nil, nil, nil), nil
	}
	svc.LoadOKXPrices = func(ctx context.Context) (map[string]collection.Quote, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	task := refreshSpot(t, ctx, svc, account)
	eventually(t, ctx, "round price diagnostics did not settle", func() bool {
		var shared, fallback *string
		for _, price := range readObservationAPI(t, svc, task.Batch).Prices {
			if price.Instrument != "crypto:"+asset || price.State == "running" {
				continue
			}
			shared, fallback = price.Reason, price.OKXFallbackReason
		}
		if shared == nil {
			return false
		}
		if fallback == nil {
			return false
		}
		if *shared != "no_eligible_market_quote" || *fallback != "price_source_timeout" {
			t.Fatalf("shared reason = %v, fallback reason = %v", *shared, fallback)
		}
		return true
	})
}

type okxWalletFixture func(context.Context, okxapi.Credentials, string, url.Values, any) error

func (f okxWalletFixture) Get(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
	return f(ctx, credentials, path, query, out)
}

func TestValuationRetainsBothOKXPartialEarnReasons(t *testing.T) {
	for _, tc := range []struct {
		name, partialBalances string
		hasConfirmedCash      bool
	}{
		{name: "invalid USD balance", partialBalances: `[{"ccy":"USD","amt":"bad"},{"ccy":"USDT","amt":"1"}]`},
		{name: "confirmed USD with invalid USDT balance", partialBalances: `[{"ccy":"USD","amt":"5"},{"ccy":"USDT","amt":"bad"}]`, hasConfirmedCash: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool, account := independentRegressionAccount(t)
			if _, err := pool.Exec(ctx, "UPDATE bifrost.accounts SET provider='okx' WHERE id=$1", account); err != nil {
				t.Fatal(err)
			}
			var partial atomic.Bool
			collector := okx.Collector{QuantityOnly: true, Client: okxWalletFixture(func(_ context.Context, _ okxapi.Credentials, path string, _ url.Values, out any) error {
				var data string
				switch path {
				case okxapi.AccountConfig:
					data = `[{"uid":"42","perm":"read_only"}]`
				case "/api/v5/finance/savings/balance":
					data = `[{"ccy":"USD","amt":"5"}]`
					if partial.Load() {
						data = tc.partialBalances
					}
				case okxapi.AssetBillsHistory:
					data = `[]`
					if partial.Load() {
						data = `[{"billId":"bad","type":"339","ccy":"USD","balChg":"1","ts":"123"}]`
					}
				default:
					return fmt.Errorf("unexpected OKX route %q", path)
				}
				return json.Unmarshal([]byte(data), out)
			})}
			svc := NewService(ctx, pool, func(ctx context.Context, _, wallet string, book *collection.PriceBook) (collection.Result, error) {
				return collector.Collect(ctx, wallet, book)
			})
			svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
				return AccountMetadata{Provider: "okx", Scopes: []string{"earn"}}, nil
			}
			svc.Validate = func(context.Context, string) error { return nil }
			svc.EnableIndependentSnapshots(nil)
			svc.IndependentSnapshots = true
			for _, want := range []string{"succeeded", "partial"} {
				partial.Store(want == "partial")
				tasks, err := svc.Refresh(ctx, []string{account}, []string{"earn"})
				if err != nil || len(tasks) != 1 || tasks[0].State != "started" {
					t.Fatalf("refresh: %+v %v", tasks, err)
				}
				eventually(t, ctx, "earn refresh did not settle", func() bool {
					status, err := svc.Status(ctx, tasks[0].Batch)
					if err != nil {
						t.Fatal(err)
					}
					return len(status) == 1 && status[0].State == want
				})
				if want == "partial" && tc.hasConfirmedCash {
					w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+tasks[0].Batch+"&accountIds="+account)
					assertHistoryJSON(t, w, `"asset":"USD"`, `"quantity":"5"`, `"valueUsd":"5","wallet":"earn"`,
						`"priceSnapshot":{"state":"not_required"}`, `"quality":"partial"`)
					if strings.Contains(w.Body.String(), "单位缺价") {
						t.Fatalf("partial earn cash reported missing price: %s", w.Body)
					}
				}
			}
			w := historyRequest(t, svc, "/api/v1/valuation?basis=latest&accountIds="+account)
			assertHistoryJSON(t, w, `"availableTotalUsd":"5"`,
				`"failureReasons":["okx_flexible_earn_balance_invalid","okx_fixed_earn_principal_unverified"]`)
		})
	}
}

func TestBinanceOnlyMissingPriceSkipsOKX(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	asset := "BINANCE-ONLY-" + account
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{
			{Wallet: "spot", Asset: asset, Key: asset, Class: "other", Quantity: decimal.NewFromInt(1)},
		}}, nil
	})
	singleSpotAccount(svc, account)
	svc.EnableIndependentSnapshots(nil)
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		return collection.FreezeStablePrices(nil, nil, nil, nil), nil
	}
	var fallbackCalls atomic.Int32
	svc.LoadOKXPrices = func(context.Context) (map[string]collection.Quote, error) {
		fallbackCalls.Add(1)
		return nil, nil
	}
	now := time.Now()
	svc.now = func() time.Time { return now }
	task := refreshSpot(t, ctx, svc, account)
	eventually(t, ctx, "legacy batch did not settle", func() bool {
		_, err := svc.Load(ctx, task.Batch, []string{account})
		return err == nil
	})
	if got := fallbackCalls.Load(); got != 0 {
		t.Fatalf("Binance-only collection requested OKX %d times", got)
	}
	okxAccount := uuid()
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES($1,'okx',$2,'synthetic late OKX account',now()-interval '1 hour')`, okxAccount, okxAccount); err != nil {
		t.Fatal(err)
	}
	svc.LookupAccount = func(_ context.Context, id string) (AccountMetadata, error) {
		provider := "binance"
		if id == okxAccount {
			provider = "okx"
		}
		return AccountMetadata{Provider: provider, Scopes: []string{"spot"}}, nil
	}
	okxTask := refreshSpot(t, ctx, svc, okxAccount)
	eventually(t, ctx, "same-slot OKX batch did not settle", func() bool {
		_, err := svc.Load(ctx, okxTask.Batch, []string{okxAccount})
		return err == nil
	})
	if got := fallbackCalls.Load(); got != 1 {
		t.Fatalf("same-slot OKX holding requested %d fallbacks, want one", got)
	}

}

func TestLegacyOKXWalletDoesNotWaitForFallbackWhenSharedPriceIsAvailable(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.accounts SET provider='okx' WHERE id=$1", account); err != nil {
		t.Fatal(err)
	}
	asset := "LEGACY-SHARED-" + account
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{Complete: true, ObservedAt: time.Now().UTC(), Items: []holdings.Item{
			{Wallet: "spot", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)},
		}}, nil
	})
	singleSpotAccount(svc, account)
	svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
		return AccountMetadata{Provider: "okx", Scopes: []string{"spot"}}, nil
	}
	svc.EnableIndependentSnapshots(nil)
	svc.PrefetchLegacyPrices = true
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		return syntheticSpotBook(asset, time.Now().UTC(), 10), nil
	}
	var fallbackCalls atomic.Int32
	svc.LoadOKXPrices = func(context.Context) (map[string]collection.Quote, error) {
		fallbackCalls.Add(1)
		return nil, nil
	}
	task := refreshSpot(t, ctx, svc, account)
	eventually(t, ctx, "legacy wallet did not receive its shared price", func() bool {
		batch, err := svc.Load(ctx, task.Batch, []string{account})
		return err == nil && len(batch.Runs) == 1 && batch.Runs[0].State == "succeeded"
	})
	if calls := fallbackCalls.Load(); calls != 0 {
		t.Fatalf("eligible shared quote still triggered %d OKX fallback requests", calls)
	}
}
