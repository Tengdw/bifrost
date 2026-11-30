package current

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestOverviewPartialEarnAndAbsentAccounts(t *testing.T) {
	at := time.Now()
	result := collection.Result{ObservedAt: at}
	result.MarkIncomplete("金融账户分项待核对")
	b := Batch{
		Accounts:           []string{"first", "second", "exchange"},
		Expected:           scopePlan{"exchange": {Provider: "okx", Scopes: []string{"earn"}}},
		absentCapabilities: scopePlan{"first": legacyAccountMetadata, "second": legacyAccountMetadata},
		Runs:               []Run{{Account: "exchange", Wallet: "earn", State: "partial", Reason: result.Reasons[0], Result: result}},
	}
	o := b.Overview()
	want := []string{"first 本批未采集", "second 本批未采集", "exchange earn 已采集，部分资产待核对", "exchange earn 金融账户分项待核对"}
	if !slices.Equal(o.Coverage.Reasons, want) || o.TotalUSD != nil || o.Coverage.Quality != "partial" {
		t.Fatalf("partial batch overview = %+v", o)
	}
	b.Runs[0].State = "failed"
	if reasons := b.Overview().Coverage.Reasons; !slices.Contains(reasons, "earn 未观察") || slices.Contains(reasons, want[2]) {
		t.Fatalf("failed collection reasons = %v", reasons)
	}
}

func TestHealthyAccountsRequireCompleteEquity(t *testing.T) {
	at := time.Now()
	b := Batch{
		Accounts: []string{"healthy", "unpriced", "missing", "failed", "incomplete", "late", "absent"},
		Expected: scopePlan{},
	}
	for _, account := range b.Accounts[:len(b.Accounts)-1] {
		b.Expected[account] = AccountMetadata{Provider: "sample", Scopes: []string{"cash", "brokerage"}}
		cash := collection.Result{ObservedAt: at, Complete: true}
		brokerage := cash
		state := "succeeded"
		switch account {
		case "healthy":
			brokerage.Items = []holdings.Item{{Wallet: "brokerage", Asset: "ZERO"}}
		case "unpriced":
			brokerage.Items = []holdings.Item{{Wallet: "brokerage", Asset: "UNPRICED", Quantity: decimal.NewFromInt(1)}}
			brokerage.MissingPrice("UNPRICED")
			state = "partial"
		case "failed":
			state = "failed"
		case "incomplete":
			brokerage.MarkIncomplete("数量不完整")
			state = "partial"
		case "late":
			brokerage.ObservedAt = at.Add(observationWindow + time.Second)
		}
		b.Runs = append(b.Runs, Run{Account: account, Wallet: "cash", State: "succeeded", Result: cash})
		if account != "missing" {
			b.Runs = append(b.Runs, Run{Account: account, Wallet: "brokerage", State: state, Result: brokerage})
		}
	}
	healthy, excluded := b.HealthyAccounts()
	if !slices.Equal(healthy, []string{"healthy"}) || !slices.Equal(excluded, b.Accounts[1:]) {
		t.Fatalf("healthy = %v, excluded = %v", healthy, excluded)
	}
}

func TestLatestOverviewIsolatesIncompleteAccounts(t *testing.T) {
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
	batchID, healthyID, unpricedID, failedID := uuid(), uuid(), uuid(), uuid()
	accounts := []string{healthyID, unpricedID, failedID}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM bifrost.current_items WHERE batch_id=$1`, batchID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM bifrost.current_runs WHERE batch_id=$1`, batchID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM bifrost.current_batches WHERE id=$1`, batchID); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM bifrost.accounts WHERE id::text=ANY($1)`, accounts); err != nil {
			t.Error(err)
		}
	})
	at := time.Now().UTC().Truncate(time.Second)
	expected := scopePlan{}
	for _, account := range accounts {
		expected[account] = AccountMetadata{Provider: "sample", Scopes: []string{"cash"}}
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,'sample',$1::uuid::text,'synthetic',$2)`, account, at.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
		VALUES($1,$2,to_jsonb($3::text[]),$4)`, batchID, at, accounts, expected); err != nil {
		t.Fatal(err)
	}
	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(context.Context) ([]string, error) { return accounts, nil }
	price := decimal.NewFromInt(1)
	item := func(asset string, quantity int64, price *decimal.Decimal) holdings.Item {
		return holdings.Item{Key: asset, Asset: asset, Wallet: "cash", Class: "other", Quantity: decimal.NewFromInt(quantity), Price: price}
	}
	saveResult := func(account, state, reason string, result collection.Result) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state)
			VALUES($1,$2,'cash','running')`, batchID, account); err != nil {
			t.Fatal(err)
		}
		if err := svc.saveResult(ctx, Task{Batch: batchID, Account: account, Wallet: "cash"}, state, reason, result); err != nil {
			t.Fatal(err)
		}
	}
	saveResult(healthyID, "succeeded", "", collection.Result{ObservedAt: at, Complete: true, Items: []holdings.Item{item("USD", 55, &price)}})
	partial := collection.Result{ObservedAt: at.Add(time.Second), Complete: true, Items: []holdings.Item{item("USD", 20, &price), item("UNPRICED", 1, nil)}}
	const blocked = "交易净权益超出 OKX 交易分项估值，归属待核对"
	partial.Items = append(partial.Items, item("BLOCKED", 2, nil))
	partial.Components = map[string]map[string]string{"BLOCKED": {"valuationBlockedReason": blocked}}
	partial.MissingPrice("UNPRICED")
	partial.MarkIncomplete(blocked)
	saveResult(unpricedID, "partial", strings.Join(partial.Reasons, "；"), partial)
	saveResult(failedID, "failed", "采集失败", collection.Result{})
	get := func(query string) (out struct {
		holdings.LatestOverview
		ExcludedAccountIDs []string
	}) {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/overview?basis=latest"+query, nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != 200 || err != nil {
			t.Fatalf("overview response: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return out
	}
	checkAmount := func(got *decimal.Decimal, want string) {
		t.Helper()
		if got == nil || got.String() != want {
			t.Fatalf("amount = %v, want %s", got, want)
		}
	}
	all := get("&excludeUnhealthy=true")
	if all.Batch != batchID || all.ObservedAt == nil || !all.ObservedAt.Equal(at) ||
		!slices.Equal(all.ExcludedAccountIDs, []string{unpricedID, failedID}) || !slices.Equal(all.Coverage.Accounts, []string{healthyID}) ||
		len(all.Accounts) != 1 || all.Accounts[0].Account != healthyID || len(all.Coverage.Reasons) != 0 ||
		len(all.Wallets) != 1 || all.Wallets[0].Wallet != "cash" || len(all.Symbols) != 1 || all.Symbols[0].Symbol != "USD" {
		t.Fatalf("all accounts overview: %+v", all)
	}
	checkAmount(all.TotalUSD, "55")
	checkAmount(all.Wallets[0].ValueUSD, "55")
	checkAmount(all.Wallets[0].Share, "1")
	checkAmount(all.Symbols[0].ValueUSD, "55")
	checkAmount(all.Symbols[0].Share, "1")

	regular := get("")
	if regular.TotalUSD != nil || len(regular.ExcludedAccountIDs) != 0 || len(regular.Accounts) != len(accounts) {
		t.Fatalf("overview without isolation: %+v", regular)
	}
	checkAmount(regular.Subtotal, "75")

	single := get("&accountIds=" + unpricedID)
	if single.TotalUSD != nil || len(single.ExcludedAccountIDs) != 0 || len(single.Accounts) != 1 ||
		len(single.Symbols) != 3 || !slices.Contains(single.Coverage.Reasons, "UNPRICED 1 单位缺价") {
		t.Fatalf("single account overview: %+v", single)
	}
	checkAmount(single.Subtotal, "20")
	diagnostics := strings.Join(single.Coverage.Reasons, "；")
	if strings.Contains(diagnostics, "BLOCKED 2 单位缺价") || strings.Count(diagnostics, blocked) != 1 {
		t.Fatalf("unexpected overview diagnostics: %s", diagnostics)
	}
	for _, symbol := range single.Symbols {
		if symbol.Symbol == "BLOCKED" && (symbol.ValueUSD != nil || !slices.Contains(symbol.Coverage.Reasons, blocked)) {
			t.Fatalf("blocked symbol = %+v", symbol)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_runs SET state='failed' WHERE batch_id=$1 AND account_id=$2`, batchID, healthyID); err != nil {
		t.Fatal(err)
	}
	empty := get("&excludeUnhealthy=true")
	if empty.Batch != batchID || empty.ObservedAt != nil || empty.TotalUSD != nil || empty.Subtotal != nil ||
		empty.Coverage.Quality != "unavailable" || !slices.Equal(empty.ExcludedAccountIDs, accounts) ||
		len(empty.Wallets) != 0 || len(empty.Classes) != 0 || len(empty.Symbols) != 0 || len(empty.Accounts) != 0 {
		t.Fatalf("all accounts excluded overview: %+v", empty)
	}
}
