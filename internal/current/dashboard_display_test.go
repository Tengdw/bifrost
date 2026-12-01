package current

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestDashboardAccountFallback(t *testing.T) {
	database := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}

	anchorAt := time.Date(2026, 1, 5, 4, 5, 0, 0, time.UTC)
	anchorObserved := anchorAt.Add(20 * time.Second)
	a, b, c, d := uuid(), uuid(), uuid(), uuid()
	accounts := []string{a, b, c, d}
	var batches []string
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM bifrost.current_items WHERE batch_id::text=ANY($1)",
			"DELETE FROM bifrost.current_runs WHERE batch_id::text=ANY($1)",
			"DELETE FROM bifrost.current_batches WHERE id::text=ANY($1)",
		} {
			if _, err := pool.Exec(ctx, query, batches); err != nil {
				t.Error(err)
			}
		}
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id::text=ANY($1)", accounts); err != nil {
			t.Error(err)
		}
	})
	for _, account := range accounts {
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,'sample',$1::uuid::text,'synthetic',$2)`, account, anchorAt.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(context.Context) ([]string, error) { return accounts, nil }
	multi := AccountMetadata{Provider: "sample", Scopes: []string{"spot", "earn"}}
	spot := AccountMetadata{Provider: "sample", Scopes: []string{"spot"}}
	plan := scopePlan{a: spot, b: multi, c: multi, d: spot}
	svc.LookupAccount = func(_ context.Context, account string) (AccountMetadata, error) {
		return plan[account], nil
	}
	insert := func(at time.Time, ids []string, scopes scopePlan) string {
		t.Helper()
		id := uuid()
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
			VALUES($1,$2,to_jsonb($3::text[]),$4)`, id, at, ids, scopes); err != nil {
			t.Fatal(err)
		}
		batches = append(batches, id)
		return id
	}
	save := func(batch, account, wallet string, at time.Time, items ...holdings.Item) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state)
			VALUES($1,$2,$3,'running')`, batch, account, wallet); err != nil {
			t.Fatal(err)
		}
		state, reason := "succeeded", ""
		result := collection.Result{ObservedAt: at, Complete: true, Items: items}
		if at.IsZero() {
			state, reason = "failed", "合成采集故障"
		} else {
			prepareValues(&result)
			if !result.Complete {
				state, reason = "partial", joinReasons(result.Reasons)
			}
		}
		if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: wallet}, state, reason, result); err != nil {
			t.Fatal(err)
		}
	}
	item := func(wallet, asset string, quantity, price int64) holdings.Item {
		i := holdings.Item{Key: asset, Asset: asset, Wallet: wallet, Class: "other", Quantity: decimal.NewFromInt(quantity)}
		if price > 0 {
			p := decimal.NewFromInt(price)
			i.Price = &p
		}
		return i
	}
	olderAt := anchorAt.Add(-35 * time.Minute)
	older := insert(olderAt, []string{b}, scopePlan{b: multi})
	save(older, b, "spot", olderAt, item("spot", "OLDER", 100, 1))
	save(older, b, "earn", olderAt)

	sourceAt := anchorAt.Add(-30 * time.Minute)
	sourceObserved := sourceAt.Add(10 * time.Second)
	wide := AccountMetadata{Provider: "sample", Scopes: []string{"spot", "earn", "funding"}}
	source := insert(sourceAt, []string{b}, scopePlan{b: wide})
	save(source, b, "spot", sourceAt, item("spot", "BTC", 5, 2))
	save(source, b, "earn", sourceObserved, item("earn", "EARN", 10, 3))
	save(source, b, "funding", sourceObserved.Add(time.Second), item("funding", "OUTSIDE", 700, 1))

	narrowAt := anchorAt.Add(-25 * time.Minute)
	narrow := insert(narrowAt, []string{b}, scopePlan{b: spot})
	save(narrow, b, "spot", narrowAt, item("spot", "NARROW", 900, 1))
	unpricedAt := anchorAt.Add(-20 * time.Minute)
	unpriced := insert(unpricedAt, []string{b}, scopePlan{b: multi})
	save(unpriced, b, "spot", unpricedAt, item("spot", "UNPRICED", 5, 0))
	save(unpriced, b, "earn", unpricedAt)
	invalidWindowAt := anchorAt.Add(-15 * time.Minute)
	invalidWindow := insert(invalidWindowAt, []string{b}, scopePlan{b: multi})
	save(invalidWindow, b, "spot", invalidWindowAt, item("spot", "LATE", 900, 1))
	save(invalidWindow, b, "earn", invalidWindowAt.Add(observationWindow+time.Second))
	overlappingAt := anchorAt.Add(-10 * time.Second)
	overlapping := insert(overlappingAt, []string{b}, scopePlan{b: multi})
	save(overlapping, b, "spot", anchorAt, item("spot", "OVERLAPPING", 900, 1))
	save(overlapping, b, "earn", anchorAt)

	anchor := insert(anchorAt, accounts, plan)
	save(anchor, a, "spot", anchorAt, item("spot", "BTC", 6, 10))
	save(anchor, b, "spot", anchorObserved, item("spot", "NEW", 80, 1))
	save(anchor, b, "earn", time.Time{})
	save(anchor, c, "spot", anchorAt, item("spot", "USD", 20, 1), item("spot", "UNKNOWN", 1, 0))
	save(anchor, c, "earn", anchorAt)
	save(anchor, d, "spot", time.Time{})

	type response struct {
		holdings.LatestOverview
		Display            dashboardDisplay
		ExcludedAccountIDs []string
	}
	get := func(wantBatch string, query url.Values) response {
		t.Helper()
		query.Set("basis", "latest")
		query.Set("accountFallback", "true")
		rec := httptest.NewRecorder()
		svc.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/overview?"+query.Encode(), nil))
		var got response
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil {
			t.Fatalf("dashboard response: %d %s (%v)", rec.Code, rec.Body, err)
		}
		if got.Batch != wantBatch {
			t.Fatalf("anchor batch = %s, want %s", got.Batch, wantBatch)
		}
		return got
	}
	assertAmount := func(want string, amount *decimal.Decimal) {
		t.Helper()
		if amount == nil || amount.String() != want {
			t.Fatalf("amount = %v, want %s", amount, want)
		}
	}
	assertAccountFallback := func(row dashboardAccount) {
		t.Helper()
		if row.Account != b || row.Source != "fallback" || row.SourceBatchID == nil || *row.SourceBatchID != source ||
			row.SourceObservedAt == nil || !row.SourceObservedAt.Equal(sourceObserved) ||
			row.CurrentStatus != "partial" || row.CurrentObservedAt == nil || !row.CurrentObservedAt.Equal(anchorObserved) ||
			!slices.Equal(row.ExpectedWallets, []string{"spot", "earn"}) || !slices.Equal(row.ObservedWallets, []string{"spot"}) {
			t.Fatalf("fallback account = %+v", row)
		}
		assertAmount("40", row.Total)
		assertAmount("40", row.PricedSubtotalUSD)
		assertAmount("10", row.Wallets[0].ValueUSD)
		assertAmount("30", row.Wallets[1].ValueUSD)
	}
	t.Run("single", func(t *testing.T) {
		got := get(anchor, url.Values{"accountIds": {b}})
		if got.TotalUSD != nil {
			t.Fatalf("actual total = %v", got.TotalUSD)
		}
		assertAmount("80", got.Subtotal)
		assertAmount("40", got.Display.TotalUSD)
		assertAccountFallback(got.Display.AccountRows[0])
	})
	t.Run("mixed", func(t *testing.T) {
		got := get(anchor, url.Values{"accountIds": {a, b}})
		if got.TotalUSD != nil || len(got.Display.Symbols) != 2 || len(got.Display.Allocation) != 2 {
			t.Fatalf("mixed dashboard = %+v", got)
		}
		assertAmount("100", got.Display.TotalUSD)
		assertAccountFallback(got.Display.AccountRows[1])
		btc := got.Display.Symbols[0]
		if btc.Symbol != "BTC" {
			t.Fatalf("first symbol = %s", btc.Symbol)
		}
		assertAmount("70", btc.ValueUSD)
		assertAmount("0.7", btc.Share)
		assertAmount("70", got.Display.Allocation[0].ValueUSD)
		assertAmount("0.7", got.Display.Allocation[0].Share)

		path := "/api/v1/calendar/" + anchorAt.In(beijing).Format(time.DateOnly) + "?basis=latest&batchId=" + anchor
		rec := httptest.NewRecorder()
		svc.serveHistory(rec, httptest.NewRequest("GET", path, nil), []string{a, b}, anchorAt.Add(time.Minute))
		assertHistoryJSON(t, rec, `"closingUsd":null`, `"assetChangeUsd":null`, `"pnlUsd":null`)
	})
	t.Run("all", func(t *testing.T) {
		// 较新的单账号采集不会替换组合锚点，也不能成为旧锚点的回退来源。
		laterAt := anchorAt.Add(time.Minute)
		later := insert(laterAt, []string{b}, scopePlan{b: multi})
		save(later, b, "spot", laterAt, item("spot", "LATER", 900, 1))
		save(later, b, "earn", laterAt)
		got := get(anchor, url.Values{"excludeUnhealthy": {"true"}})
		assertAmount("60", got.TotalUSD)
		if !slices.Equal(got.ExcludedAccountIDs, []string{b, c, d}) {
			t.Fatalf("legacy exclusions = %v", got.ExcludedAccountIDs)
		}
		display := got.Display
		if display.TotalUSD != nil || len(display.AccountRows) != 4 || len(display.Symbols) != 4 ||
			display.CollectionObservedAt == nil || !display.CollectionObservedAt.Equal(anchorObserved) {
			t.Fatalf("all accounts display = %+v", display)
		}
		assertAmount("120", display.PricedSubtotalUSD)
		assertAccountFallback(display.AccountRows[1])
		partial := display.AccountRows[2]
		if partial.Account != c || partial.CurrentStatus != "partial" || partial.Source != "current" ||
			partial.SourceBatchID == nil || *partial.SourceBatchID != anchor || partial.Total != nil ||
			!slices.Equal(partial.ExpectedWallets, partial.ObservedWallets) {
			t.Fatalf("never-complete account = %+v", partial)
		}
		assertAmount("20", partial.PricedSubtotalUSD)
		missing := display.AccountRows[3]
		if missing.Account != d || missing.CurrentStatus != "unavailable" || missing.Source != "unavailable" ||
			missing.SourceBatchID != nil || missing.SourceObservedAt != nil || missing.CurrentObservedAt != nil ||
			missing.Total != nil || missing.PricedSubtotalUSD != nil || len(missing.ObservedWallets) != 0 {
			t.Fatalf("unavailable account = %+v", missing)
		}
		assertAmount("90", display.Allocation[0].Subtotal)
		assertAmount("70", display.Symbols[0].PricedSubtotalUSD)
		assertAmount("30", display.Symbols[1].PricedSubtotalUSD)
		if display.Symbols[3].Symbol != "UNKNOWN" || display.Symbols[3].PricedSubtotalUSD != nil {
			t.Fatalf("missing-price symbol = %+v", display.Symbols[3])
		}

		mixed := get(later, url.Values{"accountIds": {a, b}})
		absent := mixed.Display.AccountRows[0]
		if mixed.TotalUSD != nil || absent.Account != a || absent.CurrentStatus != "unavailable" ||
			absent.CurrentObservedAt != nil || absent.Source != "fallback" || absent.SourceBatchID == nil ||
			*absent.SourceBatchID != anchor || absent.SourceObservedAt == nil || !absent.SourceObservedAt.Equal(anchorAt) {
			t.Fatalf("account absent from explicit anchor = %+v", absent)
		}
		assertAmount("60", absent.Total)
		assertAmount("960", mixed.Display.TotalUSD)
	})
}
