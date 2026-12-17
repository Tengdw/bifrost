package current

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

func TestCollectionProgressDoesNotRecountSharedPricesOnRetry(t *testing.T) {
	_, pool := independentHistoryFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	target := time.Now().UTC().Truncate(collectionInterval)
	a := historyAccount(t, pool, target.Add(-time.Hour))
	b := historyAccount(t, pool, target.Add(-time.Hour))
	asset := "PRICE01-" + a
	service := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{{
			Wallet: "spot", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2),
		}}}, nil
	})
	service.EnableIndependentSnapshots(nil)
	service.now = func() time.Time { return target }
	service.SetRequestGate(holdingrequest.NewGate(nil))
	service.Validate = func(context.Context, string) error { return nil }
	attempts := 0
	service.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		err := holdingrequest.Do(ctx, holdingrequest.BinanceScope, holdingrequest.BinanceScope, nil, func(context.Context) error {
			attempts++
			if attempts == 1 {
				return holdingrequest.HTTPFailure(http.StatusTooManyRequests, "2", time.Now())
			}
			return nil
		})
		// 时间略早于本轮余额收集，兼容读也可以使用同一份报价。
		at := time.Now().Add(-10 * time.Second)
		fx := collection.Quote{Price: decimal.NewFromInt(1), Path: "USDT/USD", Source: "synthetic", PricedAt: at, ReceivedAt: at}
		quote := collection.Quote{Price: decimal.NewFromInt(3), Path: asset + "/USDT", Source: "synthetic", PricedAt: at, ReceivedAt: at}
		return collection.FreezeStablePrices(map[string]collection.Quote{asset: quote}, nil, &fx, nil), err
	}
	type counters struct {
		TargetAt                       *time.Time
		Total, WaitingRetry, Succeeded int
	}
	read := func() (counters, counters) {
		t.Helper()
		w := historyRequest(t, service, "/api/v1/sync/progress?accountIds="+a+"&accountIds="+b)
		var got struct{ Quantity, Prices counters }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("progress HTTP %d: %s", w.Code, w.Body)
		}
		return got.Quantity, got.Prices
	}
	_, before := read()
	if before.TargetAt == nil || !before.TargetAt.Equal(target) {
		before = counters{}
	}
	tasks, err := service.Refresh(ctx, []string{a, b}, []string{"spot"})
	if err != nil || len(tasks) != 2 || !tasks[0].TargetAt.Equal(target) || !tasks[1].TargetAt.Equal(target) {
		t.Fatalf("refresh: %+v %v", tasks, err)
	}
	eventually(t, ctx, "shared price did not enter retry wait", func() bool {
		q, p := read()
		return q.Succeeded == 2 && p.Total == before.Total+1 && p.WaitingRetry == before.WaitingRetry+1
	})
	eventually(t, ctx, "shared price did not recover in place", func() bool {
		_, p := read()
		return p.TargetAt != nil && p.TargetAt.Equal(target) && p.Total == before.Total+1 &&
			p.Succeeded == before.Succeeded+1 && p.WaitingRetry == before.WaitingRetry
	})
	service = NewService(ctx, pool, nil)
	_, restarted := read()
	if restarted.Total != before.Total+1 || restarted.Succeeded != before.Succeeded+1 {
		t.Fatalf("price progress after service recreation: %+v", restarted)
	}
}

func TestCollectionProgressCountsOnlyLatestPriceRound(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	ctx := t.Context()
	current := time.Date(2099, 12, 1, 8, 0, 0, 0, time.UTC)
	old, walletOnly := current.Add(-15*time.Minute), current.Add(15*time.Minute)
	a := historyAccount(t, pool, old.Add(-time.Hour))
	b := historyAccount(t, pool, old.Add(-time.Hour))
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	type counts struct {
		TargetAt                                                            *time.Time
		Total, Succeeded, Failed, Running, WaitingRetry, Interrupted, Other int
	}
	type priceProgress struct {
		counts
		Shared, OKXFallback counts
	}
	read := func(account string) (counts, priceProgress) {
		t.Helper()
		path := "/api/v1/sync/progress"
		if account != "" {
			path += "?accountIds=" + account
		}
		w := historyRequest(t, svc, path)
		var got struct {
			Quantity counts
			Prices   priceProgress
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("progress HTTP %d: %s", w.Code, w.Body)
		}
		return got.Quantity, got.Prices
	}
	if q, _ := read(a); q.Total != 0 || q.TargetAt != nil {
		t.Fatalf("empty quantity progress: %+v", q)
	}

	addPrice := func(target time.Time, instrument, state string, fallback *string) {
		exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state,okx_fallback_state)
			VALUES($1,$2,$1,$3,$4)`, target, instrument, state, fallback)
	}
	addWallet := func(target time.Time, account, state string) {
		batch := uuid()
		exec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,target_at)
			VALUES($1,$2,jsonb_build_array($3::text),$2)`, batch, target, account)
		exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'spot',$3)`,
			batch, account, state)
	}
	addPrice(old, "crypto:BTC", "succeeded", nil)
	addPrice(old, "crypto:ETH", "succeeded", nil)
	fallback := "succeeded"
	addPrice(current, "crypto:BTC", "failed", &fallback)
	addPrice(current, "crypto:SOL", "running", nil)
	addWallet(current, a, "failed")
	addWallet(walletOnly, a, "succeeded")
	addWallet(current, b, "running")

	q, p := read(a)
	if q.TargetAt == nil || !q.TargetAt.Equal(walletOnly) || q.Total != 1 || q.Succeeded != 1 ||
		p.TargetAt == nil || !p.TargetAt.Equal(current) || p.Total != 3 || p.Succeeded != 1 || p.Failed != 1 || p.Running != 1 ||
		p.Shared.Total != 2 || p.OKXFallback.Total != 1 {
		t.Fatalf("wallet-only refresh or exact price round: quantity=%+v prices=%+v", q, p)
	}
	q, p = read(b)
	if q.TargetAt == nil || !q.TargetAt.Equal(current) || q.Running != 1 || p.Total != 3 || !p.TargetAt.Equal(current) {
		t.Fatalf("account selection changed workspace prices: quantity=%+v prices=%+v", q, p)
	}

	// The newer wallet-only round belongs to a disabled account.
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{b}, nil }
	q, p = read("")
	if q.TargetAt == nil || !q.TargetAt.Equal(current) || q.Total != 1 || q.Running != 1 || p.Total != 3 {
		t.Fatalf("default progress included disabled account: quantity=%+v prices=%+v", q, p)
	}
	q, _ = read(a)
	if q.TargetAt == nil || !q.TargetAt.Equal(walletOnly) || q.Total != 1 || q.Succeeded != 1 {
		t.Fatalf("explicit disabled account scope changed: %+v", q)
	}
	svc.AllAccounts = func(context.Context) ([]string, error) { return nil, nil }
	q, p = read("")
	if q.TargetAt != nil || q.Total != 0 || p.Total != 3 {
		t.Fatalf("no enabled accounts: quantity=%+v prices=%+v", q, p)
	}
	svc.AllAccounts = nil

	addPrice(current, "crypto:XRP", "succeeded", nil)
	exec(`UPDATE bifrost.collection_price_tasks SET finished_at=$2 WHERE target_at=$1`, old, walletOnly)
	_, p = read(a)
	if p.Total != 4 || p.Succeeded != 2 || p.Running != 1 || !p.TargetAt.Equal(current) {
		t.Fatalf("new instrument or old round finishing late: %+v", p)
	}
	if err := svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	q, p = read(b)
	if q.Interrupted != 1 || q.Running != 0 || p.Total != 4 || p.Interrupted != 1 || p.Running != 0 {
		t.Fatalf("recovered progress: quantity=%+v prices=%+v", q, p)
	}
	pool.Close()
	w := historyRequest(t, svc, "/api/v1/sync/progress")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"read_failed"`) {
		t.Fatalf("read error HTTP %d: %s", w.Code, w.Body)
	}
}
