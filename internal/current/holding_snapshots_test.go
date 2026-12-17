package current

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"bifrost/internal/auth"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestHoldingSnapshotStatusesUseTheBatchRoundAndValuationSources(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	ctx := t.Context()
	target := time.Date(2026, 5, 5, 3, 30, 0, 0, time.UTC)
	old := target.Add(-15 * time.Minute)
	svc.now = func() time.Time { return target.Add(time.Minute) }
	account := historyAccount(t, pool, old.Add(-time.Hour))
	batch, baseline := uuid(), uuid()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,to_jsonb(ARRAY[$3::text]),jsonb_build_object($3::text,jsonb_build_object('provider','binance','scopes','["spot","funding","earn"]'::jsonb)))`, batch, target, account)
	asset := "P04-" + account
	btc := holdings.Item{Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)}
	record := func(wallet, id string, at time.Time, state quantity.State, items ...quantity.Holding) {
		t.Helper()
		confirmed := &at
		if state != quantity.Complete {
			confirmed = nil
		}
		err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: wallet},
			quantity.Observation{Attempt: quantity.Attempt{ID: id, TargetAt: at, ObservedAt: confirmed, FinishedAt: &at, State: state}, Holdings: items})
		if err != nil {
			t.Fatal(err)
		}
	}
	fact := quantity.Holding{Identity: quantity.Identity{Key: asset, Asset: asset}, Class: "other", Quantity: btc.Quantity}
	cash := holdings.Item{Key: "USD", Asset: "USD", Class: "other", Quantity: decimal.NewFromInt(9)}
	zero := holdings.Item{Key: "ZERO", Asset: "ZERO", Class: "other", Quantity: decimal.Zero}
	for _, wallet := range []string{"spot", "funding", "earn"} {
		exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,$3,'running')`, batch, account, wallet)
		state, reason := "failed", "request_timeout"
		result := collection.Result{}
		if wallet == "spot" {
			state, reason = "succeeded", ""
			result = collection.Result{ObservedAt: target, Complete: true, Items: []holdings.Item{btc, cash, zero}}
			result.MissingPrice(btc.Asset)
			record(wallet, baseline, old, quantity.Complete, fact)
			record(wallet, batch, target, quantity.Complete, fact,
				quantity.Holding{Identity: quantity.Identity{Key: "USD", Asset: "USD"}, Class: "other", Quantity: cash.Quantity},
				quantity.Holding{Identity: quantity.Identity{Key: "ZERO", Asset: "ZERO"}, Class: "other", Quantity: zero.Quantity})
		} else {
			if wallet == "funding" {
				record(wallet, baseline, old, quantity.Complete, fact)
			}
			if wallet == "earn" {
				record(wallet, baseline, old, quantity.Complete)
			}
			record(wallet, batch, target, quantity.Failed)
		}
		if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: wallet}, state, reason, result); err != nil {
			t.Fatal(err)
		}
	}
	prices := priceobservations.NewStore(pool)
	key := priceobservations.Key{Instrument: "crypto:" + asset, Scope: priceobservations.Shared}
	quote := (collection.Quote{Price: decimal.NewFromInt(11), Source: "synthetic", Path: "BTC/USD", PricedAt: old, ReceivedAt: old}).WithUSDBasis("synthetic")
	if _, err := prices.Write(ctx, priceobservations.Observation{Key: key, TargetAt: old, AttemptedAt: old, Origin: priceobservations.Live, Quote: &quote}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state,reason)
		VALUES($1,$3,$1,$1,'failed','price_source_timeout'),($2,$3,$2,$2,'succeeded',NULL)`, target, target.Add(15*time.Minute), key.Instrument)

	path := "/api/v1/holdings?batchId=" + batch + "&accountIds=" + account + "&snapshotStatus=true"
	const origin = "https://holding-status.example"
	authentication, err := auth.New(pool, origin)
	if err != nil {
		t.Fatal(err)
	}
	protected := authentication.Require(svc.Handler())
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, httptest.NewRequest("GET", origin+path, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated holdings: HTTP %d", w.Code)
	}
	read := func(query string) *httptest.ResponseRecorder {
		t.Helper()
		return historyRequest(t, svc, query)
	}
	w = read(path)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("holding status response must not be cached")
	}
	var got struct {
		TargetAt time.Time
		Items    []struct {
			Wallet                          string
			Coverage                        holdings.Coverage
			BatchMissingPriceReason         string
			Quantity, ValueUSD              *string
			QuantitySnapshot, PriceSnapshot struct{ State, QuoteScope string }
			Valuation                       struct {
				ValueUSD    string
				PriceSource struct {
					TargetAt    time.Time
					QuoteSource string
				}
				QuantitySource struct {
					State    string
					SourceAt time.Time
				}
			}
		}
		QuantitySnapshots []struct{ Wallet, State string }
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
	if !got.TargetAt.Equal(target) || len(got.Items) != 4 || len(got.QuantitySnapshots) != 3 {
		t.Fatalf("wrong round or row scope: %s", w.Body)
	}
	for _, row := range got.Items {
		if row.Quantity != nil && (*row.Quantity == "0" || *row.Quantity == "9") {
			continue
		}
		if row.PriceSnapshot.State != "failed" || row.PriceSnapshot.QuoteScope != "shared" ||
			row.ValueUSD != nil || row.Valuation.ValueUSD != "22" ||
			!row.Valuation.PriceSource.TargetAt.Equal(old) || row.Valuation.PriceSource.QuoteSource != "synthetic" {
			t.Fatalf("wrong price or valuation source: %s", w.Body)
		}
		switch row.Wallet {
		case "spot":
			if row.QuantitySnapshot.State != "succeeded" || row.Quantity == nil || *row.Quantity != "2" {
				t.Fatalf("wrong strict quantity: %s", w.Body)
			}
		case "funding":
			if row.QuantitySnapshot.State != "failed" || row.Quantity != nil ||
				row.Valuation.QuantitySource.State != "carried" || !row.Valuation.QuantitySource.SourceAt.Equal(old) {
				t.Fatalf("wrong carried quantity: %s", w.Body)
			}
		default:
			t.Fatalf("fabricated holding: %s", w.Body)
		}
	}
	w = read(path + "&wallet=earn")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		len(got.Items) != 0 || len(got.QuantitySnapshots) != 1 ||
		got.QuantitySnapshots[0].Wallet != "earn" || got.QuantitySnapshots[0].State != "failed" {
		t.Fatalf("failed wallet without holdings: %s", w.Body)
	}

	recovered := (collection.Quote{Price: decimal.NewFromInt(13), Source: "synthetic retry", Path: "BTC/USD", PricedAt: target, ReceivedAt: target}).WithUSDBasis("synthetic")
	now := svc.now
	recoveredDuringRead := false
	svc.now = func() time.Time {
		if !recoveredDuringRead {
			recoveredDuringRead = true
			err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				if _, err := priceobservations.NewStore(tx).Write(ctx, priceobservations.Observation{
					Key: key, TargetAt: target, AttemptedAt: target, Origin: priceobservations.Live, Quote: &recovered,
				}); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks SET state='succeeded',reason=NULL WHERE target_at=$1 AND instrument=$2`, target, key.Instrument)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		return now()
	}
	w = read(path + "&wallet=spot")
	svc.now = now
	if !recoveredDuringRead || w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("read across recovery: %s", w.Body)
	}
	for _, row := range got.Items {
		if row.Quantity == nil || *row.Quantity != "2" {
			continue
		}
		if row.PriceSnapshot.State != "failed" || row.ValueUSD != nil ||
			row.Valuation.ValueUSD != "22" || !row.Valuation.PriceSource.TargetAt.Equal(old) || row.Coverage.Quality != "unpriced" {
			t.Fatalf("response mixed evidence across price recovery: %s", w.Body)
		}
	}
	w = read(path + "&wallet=spot")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 3 {
		t.Fatalf("read recovered prices: %s", w.Body)
	}
	want := map[string]string{"2": "26", "9": "9", "0": "0"}
	for _, row := range got.Items {
		if row.Quantity == nil || row.ValueUSD == nil || want[*row.Quantity] != *row.ValueUSD ||
			row.QuantitySnapshot.State != "succeeded" || row.Coverage.Quality != "complete" || len(row.Coverage.Reasons) != 0 {
			t.Fatalf("successful strict holding or confirmed zero: %s", w.Body)
		}
		priceState := "not_required"
		if *row.Quantity == "2" {
			priceState = "succeeded"
		}
		if row.PriceSnapshot.State != priceState {
			t.Fatalf("wrong current price state: %s", w.Body)
		}
		if *row.Quantity == "2" && row.BatchMissingPriceReason != btc.MissingReason() {
			t.Fatalf("lost frozen batch price evidence: %s", w.Body)
		}
	}
	w = read(path + "&wallet=funding")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 {
		t.Fatalf("read quantity-only failure: %s", w.Body)
	}
	if row := got.Items[0]; row.QuantitySnapshot.State != "failed" || row.PriceSnapshot.State != "succeeded" ||
		row.Quantity != nil || row.ValueUSD != nil || row.Valuation.ValueUSD != "26" {
		t.Fatalf("quantity-only failure or strict amount overwritten: %s", w.Body)
	}

	spotOnly := uuid()
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		SELECT $2,requested_at + interval '1 second',target_at,accounts,expected_scopes FROM bifrost.current_batches WHERE id=$1`, batch, spotOnly)
	exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'spot','running')`, spotOnly, account)
	if err := svc.saveResult(ctx, Task{Batch: spotOnly, Account: account, Wallet: "spot"}, "succeeded", "",
		collection.Result{ObservedAt: target, Complete: true, Items: []holdings.Item{btc, cash, zero}}); err != nil {
		t.Fatal(err)
	}
	record("spot", spotOnly, target, quantity.Complete, fact,
		quantity.Holding{Identity: quantity.Identity{Key: "USD", Asset: "USD"}, Class: "other", Quantity: cash.Quantity},
		quantity.Holding{Identity: quantity.Identity{Key: "ZERO", Asset: "ZERO"}, Class: "other", Quantity: zero.Quantity})
	w = read(strings.Replace(path, batch, spotOnly, 1) + "&wallet=funding")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 ||
		len(got.QuantitySnapshots) != 1 || got.QuantitySnapshots[0].State != "not_collected" {
		t.Fatalf("spot-only refresh lost carried funding: %s", w.Body)
	}
	row := got.Items[0]
	if row.Wallet != "funding" || row.Quantity != nil || row.ValueUSD != nil || row.QuantitySnapshot.State != "not_collected" ||
		row.Valuation.ValueUSD != "26" || !row.Valuation.PriceSource.TargetAt.Equal(target) ||
		row.Valuation.QuantitySource.State != "carried" || !row.Valuation.QuantitySource.SourceAt.Equal(old) {
		t.Fatalf("wrong carried evidence for unrequested wallet: %s", w.Body)
	}

}

func TestHoldingSnapshotRetainsQuantitiesFromOtherBatchesAndSelectedAccounts(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	ctx := t.Context()
	target := time.Date(2026, 5, 5, 3, 30, 0, 0, time.UTC)
	old := target.Add(-15 * time.Minute)
	svc.now = func() time.Time { return target.Add(time.Minute) }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	first := historyAccount(t, pool, old.Add(-time.Hour))
	firstBatch, fundingSameRound := uuid(), uuid()
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,to_jsonb(ARRAY[$3::text]),jsonb_build_object($3::text,jsonb_build_object('provider','binance','scopes','["spot","funding"]'::jsonb)))`, firstBatch, target, first)
	exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'spot','succeeded')`, firstBatch, first)
	if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: first, Provider: "binance", Wallet: "spot"},
		quantity.Observation{Attempt: quantity.Attempt{
			ID: firstBatch, TargetAt: target, ObservedAt: &target, FinishedAt: &target, State: quantity.Complete,
		}}); err != nil {
		t.Fatal(err)
	}
	fundingAsset := "FUND-" + first
	if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: first, Provider: "binance", Wallet: "funding"},
		quantity.Observation{
			Attempt:  quantity.Attempt{ID: fundingSameRound, TargetAt: target, ObservedAt: &target, FinishedAt: &target, State: quantity.Complete},
			Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: fundingAsset, Asset: fundingAsset}, Class: "other", Quantity: decimal.NewFromInt(1)}},
		}); err != nil {
		t.Fatal(err)
	}
	recovered := (collection.Quote{Price: decimal.NewFromInt(13), Source: "synthetic", Path: fundingAsset + "/USD",
		PricedAt: target, ReceivedAt: target}).WithUSDBasis("synthetic")
	if _, err := priceobservations.NewStore(pool).Write(ctx, priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "crypto:" + fundingAsset, Scope: priceobservations.Shared},
		TargetAt: target, AttemptedAt: target, Origin: priceobservations.Live, Quote: &recovered,
	}); err != nil {
		t.Fatal(err)
	}

	other := historyAccount(t, pool, old.Add(-time.Hour))
	otherBatch := uuid()
	if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: other, Provider: "binance", Wallet: "funding"},
		quantity.Observation{
			Attempt:  quantity.Attempt{ID: otherBatch, TargetAt: old, ObservedAt: &old, FinishedAt: &old, State: quantity.Complete},
			Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: "USD", Asset: "USD", Kind: "cash"}, Class: "other", Quantity: decimal.NewFromInt(17)}},
		}); err != nil {
		t.Fatal(err)
	}
	svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) { return legacyAccountMetadata, nil }

	var got struct {
		NextCursor string
		Items      []struct {
			AccountID, Wallet  string
			Quantity, ValueUSD *string
			QuantitySnapshot   struct{ State string }
			Valuation          struct {
				ValueUSD       string
				QuantitySource struct {
					ObservationID      string
					SourceAt, TargetAt time.Time
				}
			}
		}
		QuantitySnapshots []struct{ AccountID, Wallet, State string }
	}
	path := "/api/v1/holdings?batchId=" + firstBatch + "&accountIds=" + first + "&accountIds=" + other + "&snapshotStatus=true&wallet=funding"
	w := historyRequest(t, svc, path)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		len(got.Items) != 2 || len(got.QuantitySnapshots) != 2 {
		t.Fatalf("missing quantities used by valuation for selected accounts: %s", w.Body)
	}
	for _, snapshot := range got.QuantitySnapshots {
		if snapshot.State != "not_collected" || snapshot.Wallet != "funding" {
			t.Fatalf("wrong wallet status: %s", w.Body)
		}
	}
	wantSource := map[string]struct {
		batch, value string
		at           time.Time
	}{first: {fundingSameRound, "13", target}, other: {otherBatch, "17", old}}
	for _, row := range got.Items {
		want, ok := wantSource[row.AccountID]
		source := row.Valuation.QuantitySource
		if !ok || row.Wallet != "funding" || row.Quantity != nil || row.ValueUSD != nil ||
			row.QuantitySnapshot.State != "not_collected" || row.Valuation.ValueUSD != want.value ||
			source.ObservationID != want.batch || !source.SourceAt.Equal(want.at) || !source.TargetAt.Equal(want.at) {
			t.Fatalf("wrong batch amount or valuation evidence: %s", w.Body)
		}
		delete(wantSource, row.AccountID)
	}

	got.Items = nil
	w = historyRequest(t, svc, path+"&limit=1")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 || got.NextCursor == "" {
		t.Fatalf("expected first page and cursor: %d %s", w.Code, w.Body)
	}
	firstPageAccount, cursor := got.Items[0].AccountID, got.NextCursor
	got.NextCursor = ""
	w = historyRequest(t, svc, path+"&limit=1&cursor="+cursor)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 ||
		got.Items[0].AccountID == firstPageAccount || got.NextCursor != "" {
		t.Fatalf("unchanged row set must return second holding: %d %s", w.Code, w.Body)
	}
	remainingAccount := got.Items[0].AccountID
	cleared := target.Add(time.Second)
	if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: firstPageAccount, Provider: "binance", Wallet: "funding"},
		quantity.Observation{Attempt: quantity.Attempt{
			ID: uuid(), TargetAt: target, ObservedAt: &cleared, FinishedAt: &cleared, State: quantity.Complete,
		}}); err != nil {
		t.Fatal(err)
	}
	w = historyRequest(t, svc, path+"&limit=1&cursor="+cursor)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "holding_rows_changed") {
		t.Fatalf("changed row set must invalidate cursor: %d %s", w.Code, w.Body)
	}
	w = historyRequest(t, svc, path+"&limit=1")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 ||
		got.Items[0].AccountID != remainingAccount || got.NextCursor != "" {
		t.Fatalf("restart must return remaining holding: %d %s", w.Code, w.Body)
	}

}

func TestHoldingSnapshotPriceScopeIsSpecificToTheProvider(t *testing.T) {
	for _, marketLag := range []struct {
		name             string
		lateBook, lateFX time.Duration
	}{
		{name: "both legs at balance observation"},
		{name: "future FX", lateFX: 30 * time.Second},
		{name: "future book", lateBook: 30 * time.Second},
	} {
		t.Run(marketLag.name, func(t *testing.T) {
			svc, pool := independentHistoryFixture(t)
			ctx := t.Context()
			target := time.Date(2026, 5, 5, 4, 0, 0, 0, time.UTC)
			svc.now = func() time.Time { return target.Add(time.Minute) }
			binance := historyProviderAccount(t, pool, "binance", target.Add(-time.Hour))
			okx := historyProviderAccount(t, pool, "okx", target.Add(-time.Hour))
			never := historyProviderAccount(t, pool, "okx", target.Add(-time.Hour))
			asset, batch := "P04-"+okx, uuid()
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,to_jsonb(ARRAY[$3::text,$4::text,$5::text]),
		jsonb_build_object($3::text,'{"provider":"binance","scopes":["funding"]}'::jsonb,
		$4::text,'{"provider":"okx","scopes":["funding"]}'::jsonb,$5::text,'{"provider":"okx","scopes":["funding"]}'::jsonb))`,
				batch, target, binance, okx, never)

			items := []holdings.Item{{Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2)}}
			for _, pair := range []struct{ id, provider string }{{binance, "binance"}, {okx, "okx"}} {
				exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'funding','running')`, batch, pair.id)
				fact := quantity.Holding{Identity: quantity.Identity{Key: asset, Asset: asset}, Class: "other", Quantity: items[0].Quantity}
				err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: pair.id, Provider: pair.provider, Wallet: "funding"},
					quantity.Observation{Attempt: quantity.Attempt{ID: batch, TargetAt: target, ObservedAt: &target, FinishedAt: &target, State: quantity.Complete},
						Holdings: []quantity.Holding{fact}})
				if err != nil {
					t.Fatal(err)
				}
				err = svc.saveResult(ctx, Task{Batch: batch, Account: pair.id, Wallet: "funding"}, "succeeded", "",
					collection.Result{Complete: true, ObservedAt: target, Items: items})
				if err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'funding','failed')`, batch, never)
			instrument := "crypto:" + asset
			fx := collection.Quote{Price: decimal.RequireFromString("1.02"), Path: "USDT/USD", Source: "synthetic FX", PricedAt: target.Add(marketLag.lateFX), ReceivedAt: target.Add(marketLag.lateFX)}
			market := collection.Quote{Price: decimal.NewFromInt(5), Path: asset + "/USDT", Source: "synthetic OKX", PricedAt: target.Add(marketLag.lateBook), ReceivedAt: target.Add(marketLag.lateBook)}
			book := collection.FreezeStablePrices(nil, nil, &fx, nil).WithOKXUSDT(map[string]collection.Quote{asset: market})
			observations, err := priceobservations.ResolveLive(ctx, book, nil, priceobservations.Request{
				Instrument: instrument, Asset: asset, Provider: "okx", Class: "other", TargetAt: target, AsOf: svc.now(),
			})
			if err != nil || len(observations) != 2 {
				t.Fatalf("mock market observations: %+v %v", observations, err)
			}
			for _, observation := range observations {
				if _, err := priceobservations.NewStore(pool).Write(ctx, observation); err != nil {
					t.Fatal(err)
				}
			}
			const unknownDiagnostic = "synthetic upstream text that must remain private"
			exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state,reason,okx_fallback_state)
		VALUES($1,$2,$1,$1,'failed',$3,'succeeded')`, target, instrument, unknownDiagnostic)
			value := "10.2"
			expected := &value
			if marketLag.lateBook != 0 || marketLag.lateFX != 0 {
				expected = nil
			}
			for _, tc := range []struct {
				account, state, scope string
				value                 *string
			}{{binance, "failed", "shared", nil}, {okx, "succeeded", "okx_usdt_fallback", expected}} {
				path := "/api/v1/holdings?snapshotStatus=true&batchId=" + batch + "&accountIds=" + tc.account
				w := historyRequest(t, svc, path)
				var got struct {
					Items []struct {
						AccountID     string
						ValueUSD      *string
						PriceSnapshot struct{ State, QuoteScope string }
						Valuation     struct {
							PriceUSD *string
						}
					}
				}
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
					len(got.Items) != 1 || strings.Contains(w.Body.String(), unknownDiagnostic) {
					t.Fatalf("scoped holding response: %d %s", w.Code, w.Body)
				}
				row := got.Items[0]
				if row.AccountID != tc.account || row.PriceSnapshot.State != tc.state || row.PriceSnapshot.QuoteScope != tc.scope {
					t.Fatalf("cross-account quote scope: %s", w.Body)
				}
				if tc.value == nil && row.ValueUSD != nil ||
					tc.value != nil && (row.ValueUSD == nil || *row.ValueUSD != *tc.value) ||
					tc.account == okx && (row.Valuation.PriceUSD == nil || *row.Valuation.PriceUSD != "5.1") ||
					tc.account == binance && row.Valuation.PriceUSD != nil {
					t.Fatalf("scope leaked a quote or lost decimal precision: %s", w.Body)
				}
			}
			w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+never)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"items":[]`) ||
				!strings.Contains(w.Body.String(), `"state":"failed"`) {
				t.Fatalf("first failed quantity has no holdings: %s", w.Body)
			}
		})
	}
}

func TestHoldingSnapshotRetainsFrozenActualAfterQuoteExpires(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	ctx := t.Context()
	target := time.Date(2026, 5, 5, 15, 15, 0, 0, time.UTC)
	svc.now = func() time.Time { return target.Add(time.Hour) }
	account := historyAccount(t, pool, target.Add(-time.Hour))
	batch, instrument := uuid(), "synthetic-equity-"+account
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,to_jsonb(ARRAY[$3::text]),
		jsonb_build_object($3::text,'{"provider":"binance","scopes":["funding"]}'::jsonb))`, batch, target, account)
	exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'funding','running')`, batch, account)
	item := holdings.Item{Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", InstrumentID: instrument, Quantity: decimal.NewFromInt(2)}
	marketAt := target.Add(-time.Minute)
	q := (collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic equity", Path: "MU/USD",
		PricedAt: marketAt, ReceivedAt: target, MarketOpen: true, TradingDay: "2026-05-05",
		ValidBefore: target.Add(2 * time.Hour)}).WithUSDBasis("us_equity")
	item.Price = &q.Price
	scope := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}
	err := quantity.NewStore(pool).Record(ctx, scope, quantity.Observation{
		Attempt: quantity.Attempt{ID: batch, TargetAt: target, ObservedAt: &target, FinishedAt: &target, State: quantity.Complete},
		Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: item.Key, Asset: item.Asset, InstrumentID: instrument},
			Quantity: item.Quantity, Class: item.Class}},
	})
	if err != nil {
		t.Fatal(err)
	}
	key := priceobservations.Key{Instrument: "instrument:" + instrument, Scope: priceobservations.Shared}
	if _, err := priceobservations.NewStore(pool).Write(ctx, priceobservations.Observation{
		Key: key, TargetAt: target, AttemptedAt: target, Origin: priceobservations.Live, Quote: &q,
	}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state)
		VALUES($1,$2,$1,$1,'succeeded')`, target, key.Instrument)
	if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: "funding"}, "succeeded", "",
		collection.Result{ObservedAt: target, Complete: true, Items: []holdings.Item{item},
			Quotes: map[string]collection.Quote{item.Key: q}}); err != nil {
		t.Fatal(err)
	}
	w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+account)
	var result struct {
		Items []struct {
			ValueUSD      *string
			PriceSnapshot struct{ State string }
			Price         struct{ PriceUSD string }
		}
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Items) != 1 {
		t.Fatalf("read frozen holding: %d %s", w.Code, w.Body)
	}
	row := result.Items[0]
	if row.ValueUSD == nil || *row.ValueUSD != "200" || row.PriceSnapshot.State != "succeeded" || row.Price.PriceUSD != "100" {
		t.Fatalf("later lookup changed frozen actual: %s", w.Body)
	}
	for _, reason := range []string{"price_source_permission_denied", "equity_session_unverified", "equity_session_no_trades"} {
		t.Run(reason, func(t *testing.T) {
			exec(`UPDATE bifrost.collection_price_tasks SET state='failed',reason=$3 WHERE target_at=$1 AND instrument=$2`, target, key.Instrument, reason)
			history := historyRequest(t, svc, "/api/v1/sync/price-history?scope=shared&instrument="+key.Instrument)
			if history.Code != http.StatusOK || !strings.Contains(history.Body.String(), `"reason":"`+reason+`"`) {
				t.Fatalf("price history lost classified failure: %d %s", history.Code, history.Body)
			}
			w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+account)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"priceSnapshot":{"state":"failed","quoteScope":"shared","reason":"`+reason+`"}`) {
				t.Fatalf("holding lost classified failure: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestHoldingSnapshotRetainsFrozenCryptoActual(t *testing.T) {
	for _, tt := range []struct {
		name           string
		delay          time.Duration
		clear, missing bool
	}{
		{"manual refresh crosses round", 20 * time.Second, false, false},
		{"later refresh clears wallet in same round", time.Second, true, false},
		{"same-round price recovery after clearing", time.Second, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, pool := independentHistoryFixture(t)
			ctx := t.Context()
			target := time.Date(2026, 5, 5, 6, 45, 0, 0, time.UTC)
			requested := target.Add(14*time.Minute + 50*time.Second)
			observed := requested.Add(tt.delay)
			svc.now = func() time.Time { return observed.Add(5 * time.Second) }
			account := historyAccount(t, pool, target.Add(-time.Hour))
			batch := uuid()
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$3,jsonb_build_array($4::text),jsonb_build_object($4::text,'{"provider":"binance","scopes":["spot"]}'::jsonb))`,
				batch, requested, target, account)
			exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'spot','running')`, batch, account)

			asset := "P04-LATE-" + account
			q := (collection.Quote{Price: decimal.NewFromInt(13), Source: "synthetic spot", Path: asset + "/USD",
				PricedAt: requested, ReceivedAt: requested}).WithUSDBasis("synthetic")
			item := holdings.Item{Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(2), Price: &q.Price}
			key := priceobservations.Key{Instrument: "crypto:" + asset, Scope: priceobservations.Shared}
			if _, err := priceobservations.NewStore(pool).Write(ctx, priceobservations.Observation{
				Key: key, TargetAt: target, AttemptedAt: requested, Origin: priceobservations.Live, Quote: &q,
			}); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state)
		VALUES($1,$2,$3,$3,'succeeded')`, target, key.Instrument, requested)
			if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}, quantity.Observation{
				Attempt:  quantity.Attempt{ID: batch, TargetAt: target, ObservedAt: &observed, FinishedAt: &observed, State: quantity.Complete},
				Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: asset, Asset: asset}, Quantity: item.Quantity, Class: item.Class}},
			}); err != nil {
				t.Fatal(err)
			}
			result := collection.Result{ObservedAt: observed, Complete: true, Items: []holdings.Item{item}, Quotes: map[string]collection.Quote{asset: q}}
			if tt.missing {
				result.Items[0].Price = nil
				result.Quotes = nil
				result.MissingPrice(item.Asset)
			}
			if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: "spot"}, "succeeded", "", result); err != nil {
				t.Fatal(err)
			}

			w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+account)
			var got struct {
				Items []struct {
					Quantity, ValueUSD      string
					ObservedAt              time.Time
					Coverage                holdings.Coverage
					BatchMissingPriceReason string
					Valuation               struct{ ValueUSD string }
				}
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 {
				t.Fatalf("read cross-round holding: %d %s", w.Code, w.Body)
			}
			row := got.Items[0]
			if row.Quantity != "2" || row.ValueUSD != "26" || !row.ObservedAt.Equal(observed) || row.Coverage.Quality != "complete" {
				t.Fatalf("cross-round refresh lost frozen actual: %s", w.Body)
			}
			if !tt.clear {
				return
			}
			cleared := observed.Add(time.Second)
			if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "spot"}, quantity.Observation{
				Attempt: quantity.Attempt{ID: uuid(), TargetAt: target, ObservedAt: &cleared, FinishedAt: &cleared, State: quantity.Complete},
			}); err != nil {
				t.Fatal(err)
			}
			w = historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+account)
			got.Items = nil
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 {
				t.Fatalf("read original holding after clearing: %d %s", w.Code, w.Body)
			}
			row = got.Items[0]
			if row.Quantity != "2" || row.ValueUSD != "26" || !row.ObservedAt.Equal(observed) ||
				row.Coverage.Quality != "complete" || row.Valuation.ValueUSD != "0" {
				t.Fatalf("later clearing changed the original batch: %s", w.Body)
			}
			if tt.missing && row.BatchMissingPriceReason != item.MissingReason() {
				t.Fatalf("lost original price failure: %s", w.Body)
			}
		})
	}
}

func TestHoldingSnapshotPreservesRecoveredEquityEvidence(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	ctx := t.Context()
	target := time.Date(2026, 5, 5, 15, 15, 0, 0, time.UTC)
	at := target.Add(2 * time.Minute)
	svc.now = func() time.Time { return at }
	accounts := []string{historyAccount(t, pool, target.Add(-time.Hour)), historyAccount(t, pool, target.Add(-time.Hour))}
	batch := uuid()
	item := holdings.Item{Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", InstrumentID: "synthetic-recovery-" + batch, Quantity: decimal.NewFromInt(2)}
	cashPrice := decimal.NewFromInt(1)
	cash := holdings.Item{Key: "USD", Asset: "USD", AssetKind: "cash", Class: "other", Quantity: decimal.NewFromInt(10), Price: &cashPrice}
	key := priceobservations.Key{Instrument: item.InstrumentKey("binance"), Scope: priceobservations.Shared}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	record := func(account, id string, observed time.Time, items ...quantity.Holding) {
		t.Helper()
		scope := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}
		err := quantity.NewStore(pool).Record(ctx, scope, quantity.Observation{
			Attempt:  quantity.Attempt{ID: id, TargetAt: target, ObservedAt: &observed, FinishedAt: &observed, State: quantity.Complete},
			Holdings: items,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,jsonb_build_array($3::text,$4::text),jsonb_build_object($3::text,$5::jsonb,$4::text,$5::jsonb))`,
		batch, target, accounts[0], accounts[1], `{"provider":"binance","scopes":["funding"]}`)
	for _, account := range accounts {
		exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'funding','running')`, batch, account)
		record(account, batch, target, quantity.Holding{
			Identity: quantity.Identity{Key: item.Key, Asset: item.Asset, InstrumentID: item.InstrumentID},
			Class:    item.Class, Quantity: item.Quantity,
		}, quantity.Holding{Identity: quantity.Identity{Key: cash.Key, Asset: cash.Asset, Kind: "cash"}, Class: cash.Class, Quantity: cash.Quantity})
		result := collection.Result{ObservedAt: target, Complete: true, Items: []holdings.Item{item, cash}}
		result.MissingPrice(item.Asset)
		if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: "funding"}, "partial", joinReasons(result.Reasons), result); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state,reason)
		VALUES($1,$2,$1,$1,'failed','price_source_timeout')`, target, key.Instrument)

	selection := "&accountIds=" + strings.Join(accounts, "&accountIds=")
	holdingsPath := "/api/v1/holdings?snapshotStatus=true&batchId=" + batch + selection
	path := holdingsPath + "&assetClass=us_equity"
	overviewPath := "/api/v1/overview?basis=latest" + selection
	assertOverview := func(total, subtotal string) {
		t.Helper()
		w := historyRequest(t, svc, overviewPath)
		assertHistoryJSON(t, w, `"totalUsd":`+total, `"pricedSubtotalUsd":`+subtotal)
	}
	assertOverview(`null`, `"20"`)
	type holding struct {
		AccountID, BatchMissingPriceReason string
		ValueUSD                           *string
		Coverage                           holdings.Coverage
		PriceSnapshot                      struct{ State string }
		Price                              *struct {
			PriceUSD, Source, SourceSession string
			PricedAt                        time.Time
		}
		Valuation struct{ Quantity, PriceUSD, ValueUSD *string }
	}
	read := func(path string) ([]holding, string) {
		t.Helper()
		w := historyRequest(t, svc, path)
		var page struct {
			Items      []holding
			NextCursor string
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) == 0 {
			t.Fatalf("read holdings: %d %s", w.Code, w.Body)
		}
		return page.Items, page.NextCursor
	}
	before, cursor := read(path + "&limit=1")
	if cursor == "" || before[0].ValueUSD != nil || before[0].PriceSnapshot.State != "failed" {
		t.Fatalf("first page before recovery = %+v, %q", before, cursor)
	}
	read(path + "&limit=1&cursor=" + cursor)
	q := (collection.Quote{
		Price: decimal.NewFromInt(13), Source: "synthetic regular minute", Path: "MU/USD",
		PricedAt: target, ReceivedAt: target.Add(time.Minute), ValidBefore: target.Add(3 * time.Hour),
		TradingDay: "2026-05-05", MarketOpen: true, SourceSession: collection.EquityRegular, SelectedAt: target,
	}).WithUSDBasis("us_equity")
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := priceobservations.NewStore(tx).Write(ctx, priceobservations.Observation{
			Key: key, TargetAt: target, AttemptedAt: target.Add(time.Minute), Origin: priceobservations.Live, Quote: &q,
		}); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks SET state='succeeded',reason=NULL
			WHERE target_at=$1 AND instrument=$2`, target, key.Instrument)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	stale := historyRequest(t, svc, path+"&limit=1&cursor="+cursor)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "holding_rows_changed") {
		t.Errorf("quote recovery must invalidate outstanding page: HTTP %d %s", stale.Code, stale.Body)
	}
	assertRecovered := func(rows []holding) {
		t.Helper()
		for _, row := range rows {
			if row.ValueUSD == nil || *row.ValueUSD != "26" || row.Coverage.Quality != "complete" ||
				row.PriceSnapshot.State != "succeeded" || row.BatchMissingPriceReason != item.MissingReason() {
				t.Errorf("lost recovered actual: %+v", row)
			}
			if row.Price == nil || row.Price.PriceUSD != "13" || row.Price.Source != q.Source ||
				!row.Price.PricedAt.Equal(target) || row.Price.SourceSession != string(collection.EquityRegular) {
				t.Errorf("lost recovered quote evidence: %+v", row.Price)
			}
		}
	}
	rows, _ := read(path)
	assertRecovered(rows)
	assertOverview(`"72"`, `"72"`)
	overview := historyRequest(t, svc, overviewPath)
	if strings.Contains(overview.Body.String(), "缺少合格 USD 报价") {
		t.Fatalf("recovered quote still reports a current missing price: %s", overview.Body)
	}
	page := historyRequest(t, svc, holdingsPath+"&limit=1")
	var first struct{ Overview holdings.LatestOverview }
	if page.Code != http.StatusOK || json.Unmarshal(page.Body.Bytes(), &first) != nil ||
		first.Overview.TotalUSD == nil || first.Overview.TotalUSD.String() != "72" || len(first.Overview.Coverage.Reasons) != 0 {
		t.Fatalf("first holdings page must carry a consistent overview: %s", page.Body)
	}
	t.Run("legacy first page uses the legacy overview", func(t *testing.T) {
		svc.IndependentSnapshots = false
		defer func() { svc.IndependentSnapshots = true }()
		assertOverview(`null`, `"20"`)
		overview := historyRequest(t, svc, overviewPath)
		page := historyRequest(t, svc, holdingsPath+"&limit=1")
		var separate holdings.LatestOverview
		var first struct{ Overview holdings.LatestOverview }
		if overview.Code != http.StatusOK || page.Code != http.StatusOK ||
			json.Unmarshal(overview.Body.Bytes(), &separate) != nil || json.Unmarshal(page.Body.Bytes(), &first) != nil {
			t.Fatalf("legacy reads failed: overview=%d %s, holdings=%d %s", overview.Code, overview.Body, page.Code, page.Body)
		}
		want, _ := json.Marshal(separate)
		got, _ := json.Marshal(first.Overview)
		if !bytes.Equal(got, want) || !strings.Contains(string(got), item.MissingReason()) {
			t.Fatalf("legacy overview mismatch: first page=%s, separate=%s", got, want)
		}
		rows, _ := read(path)
		for _, row := range rows {
			if row.ValueUSD != nil || row.Coverage.Quality != "partial" || row.Price != nil {
				t.Errorf("legacy strict amount differs from the original batch: %+v", row)
			}
			if row.BatchMissingPriceReason != item.MissingReason() || !slices.Contains(row.Coverage.Reasons, item.MissingReason()) {
				t.Errorf("original missing price evidence: %+v", row)
			}
			if row.Valuation.PriceUSD == nil || *row.Valuation.PriceUSD != "13" {
				t.Errorf("independent valuation evidence missing: %+v", row)
			}
		}
	})

	at = target.Add(6 * time.Minute)
	rows, _ = read(path)
	assertRecovered(rows)
	for _, row := range rows {
		if row.Valuation.PriceUSD != nil {
			t.Errorf("expired price remained in dynamic valuation: %+v", row)
		}
	}
	record(accounts[0], uuid(), at)
	rows, _ = read(path)
	assertRecovered(rows)
	for _, row := range rows {
		if row.AccountID == accounts[0] && (row.Valuation.ValueUSD == nil || *row.Valuation.ValueUSD != "0") {
			t.Errorf("clearing must remain visible in dynamic valuation: %+v", row)
		}
	}
	const walletReason = "合成钱包核对原因"
	exec(`UPDATE bifrost.current_runs SET reason=reason||'；'||$3 WHERE batch_id=$1 AND account_id=$2`, batch, accounts[0], walletReason)
	overview = historyRequest(t, svc, overviewPath)
	if !strings.Contains(overview.Body.String(), walletReason) || strings.Contains(overview.Body.String(), "缺少合格 USD 报价") {
		t.Fatalf("overview did not retain unrelated wallet reasons: %s", overview.Body)
	}
}

func TestHoldingSnapshotRejectsEquityEvidenceAfterBalance(t *testing.T) {
	for _, targetAware := range []bool{false, true} {
		name := "before activation"
		if targetAware {
			name = "after activation"
		}
		t.Run(name, func(t *testing.T) {
			svc, pool := independentHistoryFixture(t)
			ctx := t.Context()
			target := time.Date(2026, 5, 5, 15, 0, 0, 0, time.UTC)
			observed, priced := target.Add(30*time.Second), target.Add(time.Minute)
			if targetAware {
				observed, priced = target.Add(-30*time.Second), target
			}
			svc.now = func() time.Time { return priced.Add(time.Minute) }
			account, batch := historyAccount(t, pool, target.Add(-time.Hour)), uuid()
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
				VALUES($1,$2,$3,jsonb_build_array($4::text),jsonb_build_object($4::text,'{"provider":"binance","scopes":["funding"]}'::jsonb))`,
				batch, observed, target, account)
			exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,'funding','running')`, batch, account)
			item := holdings.Item{Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", InstrumentID: "synthetic-cutoff-" + batch, Quantity: decimal.NewFromInt(2)}
			if err := quantity.NewStore(pool).Record(ctx, quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}, quantity.Observation{
				Attempt: quantity.Attempt{ID: batch, TargetAt: target, ObservedAt: &observed, FinishedAt: &observed, State: quantity.Complete},
				Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: item.Key, Asset: item.Asset, InstrumentID: item.InstrumentID},
					Class: item.Class, Quantity: item.Quantity}},
			}); err != nil {
				t.Fatal(err)
			}
			result := collection.Result{ObservedAt: observed, Complete: true, Items: []holdings.Item{item}}
			result.MissingPrice(item.Asset)
			if err := svc.saveResult(ctx, Task{Batch: batch, Account: account, Wallet: "funding"}, "partial", joinReasons(result.Reasons), result); err != nil {
				t.Fatal(err)
			}
			q := (collection.Quote{Price: decimal.NewFromInt(13), Source: "synthetic regular minute", Path: "MU/USD",
				PricedAt: priced, ReceivedAt: priced, ValidBefore: target.Add(3 * time.Hour), TradingDay: "2026-05-05",
				MarketOpen: true}).WithUSDBasis("us_equity")
			if targetAware {
				q.SelectedAt, q.SourceSession = target, collection.EquityRegular
			}
			key := priceobservations.Key{Instrument: item.InstrumentKey("binance"), Scope: priceobservations.Shared}
			if _, err := priceobservations.NewStore(pool).Write(ctx, priceobservations.Observation{
				Key: key, TargetAt: target, AttemptedAt: priced, Origin: priceobservations.Live, Quote: &q,
			}); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,finished_at,state)
				VALUES($1,$2,$3,$3,'succeeded')`, target, key.Instrument, priced)
			w := historyRequest(t, svc, "/api/v1/holdings?snapshotStatus=true&batchId="+batch+"&accountIds="+account)
			var page struct {
				Items []struct{ ValueUSD *string }
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil ||
				len(page.Items) != 1 || page.Items[0].ValueUSD != nil {
				t.Fatalf("strict holding used a price after the balance observation: %s", w.Body)
			}
			assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/overview?basis=latest&accountIds="+account), `"totalUsd":null`)
		})
	}
}
