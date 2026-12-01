package current

import (
	"context"
	"encoding/json"
	"net/http/httptest"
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

func TestPositionScopesMetadata(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metadata AccountMetadata
		want     []string
	}{
		{"legacy Binance", legacyAccountMetadata, []string{"usdm"}},
		{"legacy OKX", AccountMetadata{Provider: "okx", Scopes: []string{"funding", "trading", "earn"}}, []string{"trading"}},
		{"legacy broker", AccountMetadata{Provider: "broker", Scopes: []string{"portfolio", "cash"}}, []string{"portfolio", "cash"}},
		{"declared broker", AccountMetadata{Provider: "broker", Scopes: []string{"portfolio", "cash"}, PositionScopes: []string{"portfolio"}}, []string{"portfolio"}},
		{"declared cash only", AccountMetadata{Provider: "broker", Scopes: []string{"cash"}, PositionScopes: []string{}}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.metadata)
			if err != nil {
				t.Fatal(err)
			}
			var stored AccountMetadata
			if err := json.Unmarshal(encoded, &stored); err != nil {
				t.Fatal(err)
			}
			if got := stored.positionScopes(); !stored.valid() || !slices.Equal(got, tc.want) {
				t.Fatalf("position scopes after round trip = %v, want %v", got, tc.want)
			}
		})
	}
	if (AccountMetadata{Provider: "broker", Scopes: []string{"cash"}, PositionScopes: []string{"portfolio"}}).valid() {
		t.Fatal("accepted a position scope outside the collection plan")
	}
}

func TestPartialRefreshCoverage(t *testing.T) {
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	binanceID, okxID := uuid(), uuid()
	selected := []string{binanceID, okxID}
	okx := AccountMetadata{Provider: "okx", Scopes: []string{"funding", "trading", "earn"}, PositionScopes: []string{"trading"}}
	metadata := scopePlan{binanceID: legacyAccountMetadata, okxID: okx}
	var batches []string
	t.Cleanup(func() {
		for _, table := range []string{"current_items", "current_runs", "current_batches"} {
			id := "batch_id"
			if table == "current_batches" {
				id = "id"
			}
			if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost."+table+" WHERE "+id+"::text=ANY($1)", batches); err != nil {
				t.Error(err)
			}
		}
		if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost.accounts WHERE id::text=ANY($1)", selected); err != nil {
			t.Error(err)
		}
	})
	for _, id := range selected {
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,$2,$3,'synthetic',now()-interval '1 minute')`, id, metadata[id].Provider, "coverage-"+id); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(ctx, pool, func(ctx context.Context, _, scope string, _ *collection.PriceBook) (collection.Result, error) {
		result := collection.Result{ObservedAt: BatchTime(ctx), Complete: true}
		if scope == "funding" {
			price := decimal.NewFromInt(10)
			result.Items = []holdings.Item{{Wallet: scope, Key: "USD", Asset: "USD", Class: "other", Quantity: decimal.NewFromInt(1), Price: &price}}
		}
		return result, nil
	})
	var lookups []string
	svc.LookupAccount = func(_ context.Context, account string) (AccountMetadata, error) {
		lookups = append(lookups, account)
		return metadata[account], nil
	}
	svc.Validate = func(context.Context, string) error { return nil }
	refresh := func(accounts, scopes []string) string {
		t.Helper()
		tasks, err := svc.Refresh(ctx, accounts, scopes)
		if err != nil || len(tasks) == 0 {
			t.Fatalf("refresh: %v %v", tasks, err)
		}
		id := tasks[0].Batch
		batches = append(batches, id)
		for {
			svc.mu.Lock()
			inFlight := len(svc.running) != 0
			svc.mu.Unlock()
			if !inFlight {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
		if _, err := svc.Load(ctx, id, accounts); err != nil {
			t.Fatal(err)
		}
		return id
	}
	handler := svc.Handler()
	selection := "accountIds=" + binanceID + "&accountIds=" + okxID
	type positionStatus struct {
		AccountID, Provider, Wallet, Quality string
		Reason, ObservedAt                   *string
	}
	getPositions := func(batch, accounts, filter string) []positionStatus {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/positions?batchId="+batch+"&"+accounts+filter, nil))
		var page struct {
			Items            []json.RawMessage
			PositionCoverage []positionStatus
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || page.Items == nil || len(page.Items) != 0 || page.PositionCoverage == nil {
			t.Fatalf("positions response: %d %s (%v)", rec.Code, rec.Body, err)
		}
		return page.PositionCoverage
	}
	assertMissing := func(row positionStatus, account, provider, scope string) {
		t.Helper()
		if row.AccountID != account || row.Provider != provider || row.Wallet != scope || row.Quality != "unavailable" || row.Reason == nil || *row.Reason == "" || row.ObservedAt != nil {
			t.Fatalf("expected unavailable %s/%s: %+v", provider, scope, row)
		}
	}

	funding := refresh(selected, []string{"funding"})
	metadata[okxID] = AccountMetadata{Provider: "okx", Scopes: []string{"new_scope"}, PositionScopes: []string{}}
	lookups = nil
	all := getPositions(funding, selection, "")
	if len(all) != 2 {
		t.Fatalf("funding-only positions coverage: %+v", all)
	}
	assertMissing(all[0], binanceID, "binance", "usdm")
	assertMissing(all[1], okxID, "okx", "trading")
	if filtered := getPositions(funding, selection, "&scope=trading"); len(filtered) != 1 {
		t.Fatalf("scope filter returned %+v", filtered)
	} else {
		assertMissing(filtered[0], okxID, "okx", "trading")
	}
	if filtered := getPositions(funding, selection, "&scope=funding"); len(filtered) != 0 || len(lookups) != 0 {
		t.Fatalf("non-position scope or changed provider capabilities leaked into batch: %+v, lookups %v", filtered, lookups)
	}
	metadata[okxID] = okx
	trading := refresh([]string{okxID}, []string{"trading"})
	if rows := getPositions(trading, "accountIds="+okxID, ""); len(rows) != 1 || rows[0].Wallet != "trading" || rows[0].Quality != "complete" || rows[0].ObservedAt == nil {
		t.Fatalf("fully observed position scope has extra warnings: %+v", rows)
	}

	combined := refresh(selected, nil)
	full, err := svc.Load(ctx, combined, selected)
	if err != nil {
		t.Fatal(err)
	}
	if overview := full.Overview(); overview.TotalUSD == nil || overview.TotalUSD.String() != "20" || overview.Coverage.Quality != "complete" {
		t.Fatalf("fully observed mixed-provider batch is incomplete: %+v", overview)
	}

	latest := refresh([]string{okxID}, nil)
	lookups = nil
	batch, err := svc.Load(ctx, "", selected)
	if err != nil || batch.ID != latest || !slices.Equal(lookups, []string{binanceID}) || len(batch.Expected) != 1 {
		t.Fatalf("latest batch did not resolve only the missing account: %+v %v, lookups %v", batch, err, lookups)
	}
	assertWallets := func(groups []holdings.Group, expected map[string]string) {
		t.Helper()
		if len(groups) != len(expected) {
			t.Fatalf("unexpected wallet groups: %+v", groups)
		}
		for _, group := range groups {
			if group.Coverage.Quality != expected[group.Wallet] || (group.ValueUSD != nil) != (expected[group.Wallet] == "complete") {
				t.Errorf("wrong coverage for %s: %+v", group.Wallet, group)
			}
			if group.Wallet == "funding" && (group.Subtotal == nil || group.Subtotal.String() != "10") {
				t.Errorf("lost observed funding subtotal: %+v", group)
			}
		}
	}
	assertWallets(batch.Overview().Wallets, map[string]string{"funding": "partial", "earn": "partial", "trading": "complete", "spot": "partial", "usdm": "partial"})
	if rows := getPositions(latest, selection, "&scope=usdm"); len(rows) != 1 {
		t.Fatalf("absent Binance positions coverage: %+v", rows)
	} else {
		assertMissing(rows[0], binanceID, "binance", "usdm")
	}

	close := dayStart(batch.At).AddDate(0, 0, -1)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_batches SET requested_at=$2 WHERE id=$1", latest, close.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_runs SET observed_at=$2 WHERE batch_id=$1", latest, close.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	lookups = nil
	history, err := svc.loadHistory(ctx, close.AddDate(0, 0, -1), close, close.Add(time.Minute), selected)
	if err != nil || len(lookups) != 0 {
		t.Fatalf("historical batch looked up live capabilities: %v, lookups %v", err, lookups)
	}
	assertWallets(history.overview(close.AddDate(0, 0, -1)).Wallets, map[string]string{"funding": "partial", "earn": "partial", "trading": "partial"})
}
