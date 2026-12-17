package current

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestIndependentRefreshFaultSequenceAndResourceRecovery(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	const poolSize = 6
	cfg.MinConns, cfg.MaxConns = poolSize, poolSize
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	idle := func() bool {
		stats := pool.Stat()
		return stats.TotalConns() == poolSize && stats.IdleConns() == poolSize
	}
	eventually(t, ctx, "fixed-size pool did not warm up", idle)

	type cycle struct {
		name                    string
		quantity, price         int64
		okxTimeout              bool
		total                   string
		quantitySlot, priceSlot int
	}
	cycles := []cycle{
		{"initial", 2, 90000, false, "180000", 0, 0},
		{"quantity timeout", 0, 91000, false, "182000", 0, 1},
		{"market failure and OKX timeout", 3, 0, true, "273000", 2, 1},
	}
	for range 8 {
		cycles = append(cycles, cycle{"both sources fail", 0, 0, true, "273000", 2, 1})
	}
	last := len(cycles)
	cycles = append(cycles, cycle{"both exchanges and market recover", 4, 92000, false, "368000", last, last})
	var step atomic.Int32
	// Move the test schedule without changing the application's observation clock.
	base := time.Now().UTC().Truncate(collectionInterval).Add(-time.Duration(len(cycles)+2) * collectionInterval)
	binance := historyAccount(t, pool, base.Add(-time.Minute))
	okx := uuid()
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES($1,'okx',$1::uuid::text,'synthetic timeout fixture',$2)`, okx, base.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	asset := "SYNTH-" + binance
	slot := func(i int) time.Time { return base.Add(time.Duration(i) * collectionInterval) }
	svc := NewService(ctx, pool, func(ctx context.Context, id, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		c := cycles[step.Load()]
		item := holdings.Item{Wallet: wallet, Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(c.quantity)}
		if id == okx {
			item = holdings.Item{Wallet: wallet, Key: "USD", Asset: "USD", AssetKind: "cash",
				Class: "other", Quantity: decimal.NewFromInt(10)}
		}
		if (id == binance && c.quantity == 0) || (id == okx && c.okxTimeout) {
			<-ctx.Done()
			return collection.Result{}, ctx.Err()
		}
		return collection.Result{ObservedAt: BatchTime(ctx), Complete: true, Items: []holdings.Item{item}}, nil
	})
	svc.Validate = func(context.Context, string) error { return nil }
	svc.LookupAccount = func(_ context.Context, id string) (AccountMetadata, error) {
		if id == okx {
			return AccountMetadata{Provider: "okx", Scopes: []string{"funding", "trading", "earn"}}, nil
		}
		return AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}, nil
	}
	svc.now = func() time.Time { return slot(int(step.Load())) }
	svc.EnableIndependentSnapshots(nil)
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Wallet = 150 * time.Millisecond
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, nil, 5, int(pool.Config().MaxConns)))
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		if price := cycles[step.Load()].price; price != 0 {
			return syntheticSpotBook(asset, time.Now().UTC().Add(-time.Second), price), nil
		}
		return nil, nil
	}
	// Query the live read path with a pinned target and an actual cutoff.
	reader := NewService(ctx, pool, nil)
	var goroutines int
	for i, c := range cycles {
		step.Store(int32(i))
		request := `{"accountIds":["` + binance + `","` + okx + `"]}`
		w := httptest.NewRecorder()
		svc.Handler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/refresh", strings.NewReader(request)))
		var tasks []Task
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &tasks) != nil || len(tasks) != 4 {
			t.Fatalf("%s: refresh returned %d %s", c.name, w.Code, w.Body)
		}
		batch := tasks[0].Batch
		eventually(t, ctx, c.name+": batch did not settle", func() bool {
			statuses, err := svc.Status(ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range statuses {
				if task.State == "running" {
					return false
				}
				timedOut := task.Account == okx && c.okxTimeout || task.Account == binance && c.quantity == 0
				if timedOut && (task.State != "failed" || task.Reason == nil || *task.Reason != "交易所请求超时") ||
					!timedOut && task.Wallet != "spot" && task.State != "succeeded" {
					t.Fatalf("%s: unexpected wallet result %+v", c.name, task)
				}
			}
			for _, p := range readObservationAPI(t, svc, batch).Prices {
				if p.Instrument == "crypto:"+asset && p.State != "running" {
					if (p.State == "succeeded") != (c.price != 0) {
						t.Fatalf("%s: unexpected price observation: %s", c.name, p.State)
					}
					return true
				}
			}
			return false
		})

		query := url.Values{"basis": {"latest"}, "accountIds": {binance},
			"targetAt": {slot(i).Format(time.RFC3339)}, "asOf": {time.Now().UTC().Format(time.RFC3339Nano)}}
		view := historyRequest(t, reader, "/api/v1/valuation?"+query.Encode())
		var got valuation.Overview
		if view.Code != http.StatusOK || json.Unmarshal(view.Body.Bytes(), &got) != nil ||
			got.AvailableUSD == nil || got.AvailableUSD.String() != c.total || len(got.Accounts) != 1 ||
			len(got.Accounts[0].Wallets) != 1 || len(got.Accounts[0].Wallets[0].Holdings) != 1 {
			t.Fatalf("%s: want %s USD in one wallet: HTTP %d %s", c.name, c.total, view.Code, view.Body)
		}
		h := got.Accounts[0].Wallets[0].Holdings[0]
		if h.QuantitySource.TargetAt == nil || !h.QuantitySource.TargetAt.Equal(slot(c.quantitySlot)) ||
			h.PriceSource.TargetAt == nil || !h.PriceSource.TargetAt.Equal(slot(c.priceSlot)) ||
			(got.StrictUSD != nil) != (c.quantitySlot == i && c.priceSlot == i) {
			t.Fatalf("%s: wrong sources: quantity %+v price %+v strict %v", c.name, h.QuantitySource, h.PriceSource, got.StrictUSD)
		}
		// Sample once in-flight requests have returned, with the same prewarmed
		// pool for failure and recovery. Idle pool capacity is reusable.
		resourceCtx, stop := context.WithTimeout(ctx, time.Second)
		eventually(t, resourceCtx, "settled round retained workers or connections", func() bool {
			return idle() && (i == 0 || runtime.NumGoroutine() <= goroutines+2)
		})
		stop()
		if i == 0 {
			goroutines = runtime.NumGoroutine()
		}
		t.Logf("%s: %s USD, quantity slot %d, price slot %d, goroutines %d, idle connections %d/%d",
			c.name, c.total, c.quantitySlot, c.priceSlot, runtime.NumGoroutine(), pool.Stat().IdleConns(), poolSize)
	}
}
