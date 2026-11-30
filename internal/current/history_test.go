package current

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/binance"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryWithoutAccountsReturnsUnknown(t *testing.T) {
	svc := NewService(context.Background(), nil, nil)
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/overview", nil))
	assertHistoryJSON(t, rec, `"totalUsd":null`, `"asOf":null`, `"allocation":[]`, `"quality":"unavailable"`)
	rec = httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/performance?basis=latest&days=7", nil))
	assertHistoryJSON(t, rec, `"observedAt":null`, `"closingUsd":null`, `"quality":"unavailable"`)
}

func TestDayCloseHasFixedBoundaryAndNoCashFlowInferences(t *testing.T) {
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
	account := uuid()
	if _, err := pool.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'synthetic','2023-05-01')", account, "history-test-"+account); err != nil {
		t.Fatal(err)
	}
	insert := func(at time.Time, boundary *time.Time, usd int, lateWallet string) {
		t.Helper()
		batch := uuid()
		t.Cleanup(func() {
			for _, q := range []string{
				"DELETE FROM bifrost.current_items WHERE batch_id=$1",
				"DELETE FROM bifrost.current_runs WHERE batch_id=$1",
				"DELETE FROM bifrost.current_batches WHERE id=$1",
			} {
				if _, err := pool.Exec(ctx, q, batch); err != nil {
					t.Error(err)
				}
			}
		})
		if _, err := pool.Exec(ctx, "INSERT INTO bifrost.current_batches(id,requested_at,accounts,day_close_at) VALUES($1,$2,to_jsonb($3::text[]),$4)", batch, at, []string{account}, boundary); err != nil {
			t.Fatal(err)
		}
		for _, wallet := range holdings.WalletNames {
			observed := at.Add(12 * time.Second)
			if wallet == lateWallet {
				observed = at.Add(8 * time.Minute)
			}
			if _, err := pool.Exec(ctx, "INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete) VALUES($1,$2,$3,'succeeded',$4,true)", batch, account, wallet, observed); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, "INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd) VALUES($1,$2,'spot','USD','USD','other',$3::integer,1)", batch, account, usd); err != nil {
			t.Fatal(err)
		}
	}
	// Clean up fixtures while the pool is still in scope.
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id=$1", account); err != nil {
			t.Error(err)
		}
	})
	start := time.Date(2023, 5, 10, 0, 0, 0, 0, beijing)
	close := start.AddDate(0, 0, 1)
	next := close.AddDate(0, 0, 1)
	insert(start, &start, 100, "")
	insert(close, &close, 125, "")
	insert(next, &next, 130, "usdm")
	insert(next.Add(8*time.Minute), nil, 132, "")

	svc := NewService(ctx, pool, nil)
	handler := svc.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	selection := "?accountIds=" + account
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-10"+selection), `"openingUsd":"100"`, `"closingUsd":"125"`, `"assetChangeUsd":"25"`, `"pnlUsd":null`, `"netFlowUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-11"+selection), `"openingUsd":"125"`, `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-09"+selection), `"openingUsd":null`, `"closingUsd":"100"`)
	assertHistoryJSON(t, get("/api/v1/calendar"+selection+"&month=2023-05"), `"recordedChangeSumUsd":"25"`, `"changeDays":1`, `"pnlDays":0`)

	// 旧币安采集可能在请求前记录时间，实际完成时已经超过窗口。
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_runs
		SET state='partial', quantity_complete=false, reason=$1
		WHERE account_id=$2 AND wallet='spot' AND batch_id=(
			SELECT id FROM bifrost.current_batches WHERE day_close_at=$3
		)`, outsideObservationWindow, account, close); err != nil {
		t.Fatal(err)
	}
	history, err := svc.loadHistory(ctx, start, close, close.Add(time.Hour), []string{account})
	if err != nil {
		t.Fatal(err)
	}
	overview := history.overview(start)
	if overview.TotalUSD != nil || overview.Subtotal != nil {
		t.Fatalf("late spot value counted in legacy day-close subtotal: %+v", overview)
	}
}

func TestLatestHistoryUsesPinnedCurrentBatch(t *testing.T) {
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
	insert := func(at, observed time.Time, boundary *time.Time, account string, usd int, price *int) string {
		t.Helper()
		id := uuid()
		t.Cleanup(func() {
			for _, query := range []string{
				"DELETE FROM bifrost.current_items WHERE batch_id=$1",
				"DELETE FROM bifrost.current_runs WHERE batch_id=$1",
				"DELETE FROM bifrost.current_batches WHERE id=$1",
			} {
				if _, err := pool.Exec(ctx, query, id); err != nil {
					t.Error(err)
				}
			}
		})
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts,day_close_at)
			VALUES($1,$2,to_jsonb($3::text[]),$4)`, id, at, []string{account}, boundary); err != nil {
			t.Fatal(err)
		}
		for _, wallet := range holdings.WalletNames {
			state := "succeeded"
			result := binance.Result{ObservedAt: observed, Complete: true}
			if wallet == "spot" && price == nil {
				state = "partial"
				result.Complete = false
				result.Reasons = []string{"X 缺少合格 USD 报价"}
			}
			if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete,payload)
				VALUES($1,$2,$3,$4,$5,true,$6)`, id, account, wallet, state, observed, result); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd)
			VALUES($1,$2,'spot','X','X','other',$3::integer,$4::integer)`, id, account, usd, price); err != nil {
			t.Fatal(err)
		}
		return id
	}
	today := time.Date(2024, 6, 10, 0, 0, 0, 0, beijing)
	yesterday := today.AddDate(0, 0, -1)
	now := today.Add(12 * time.Hour)
	account, other := uuid(), uuid()
	one := 1
	old := insert(yesterday, yesterday.Add(time.Second), &yesterday, account, 90, &one)
	previousDay := insert(today.Add(-10*time.Second), today.Add(-5*time.Second), nil, account, 500, &one)
	crossedMidnight := insert(today.Add(-5*time.Second), today.Add(45*time.Second), nil, account, 115, &one)
	opening := insert(today, today.Add(30*time.Second), &today, account, 100, &one)
	early := insert(today.Add(3*time.Second), today.Add(15*time.Second), nil, account, 120, &one)
	observed := today.Add(time.Hour + 15*time.Second)
	pinned := insert(today.Add(time.Hour), observed, nil, account, 110, &one)
	insert(today.Add(2*time.Hour), today.Add(2*time.Hour+time.Second), nil, account, 125, &one)
	otherBatch := insert(today.Add(3*time.Hour), today.Add(3*time.Hour+time.Second), nil, other, 999, &one)
	partial := insert(today.Add(4*time.Hour), today.Add(4*time.Hour+time.Second), nil, other, 150, nil)
	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{account, other}, nil }
	get := func(path string, selected ...string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.serveHistory(rec, httptest.NewRequest("GET", "/api/v1/"+path, nil), selected, now)
		return rec
	}
	dayPath := "calendar/2024-06-10?basis=latest"
	query := "basis=latest&batchId=" + pinned
	// PostgreSQL timestamps may decode in the local zone. Compare the instant after JSON decoding.
	day := get("calendar/2024-06-10?"+query, account)
	assertHistoryJSON(t, day, `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":"10"`, `"netFlowUsd":null`, `"pnlUsd":null`, `"returnRate":null`)
	var todayPoint dailySummary
	if err := json.Unmarshal(day.Body.Bytes(), &todayPoint); err != nil || todayPoint.ObservedAt == nil || !todayPoint.ObservedAt.Equal(observed) {
		t.Fatalf("expected observation at %s: %v (%s)", observed, err, day.Body)
	}
	window := get("performance?days=7&"+query, account)
	assertHistoryJSON(t, window, `"from":"2024-06-04"`, `"to":"2024-06-10"`, `"openingUsd":"90"`, `"closingUsd":"100"`, `"closingUsd":"110"`)
	var period historyWindow
	if err := json.Unmarshal(window.Body.Bytes(), &period); err != nil || len(period.Days) != 7 || period.Days[6].ObservedAt == nil || !period.Days[6].ObservedAt.Equal(observed) {
		t.Fatalf("latest seven-day window lost pinned observation: %v (%s)", err, window.Body)
	}
	assertHistoryJSON(t, get("calendar?month=2024-06&"+query, account), `"recordedChangeSumUsd":"20"`, `"changeDays":2`, `"closingUsd":"110"`)
	assertHistoryJSON(t, get(dayPath, account), `"closingUsd":"125"`, `"assetChangeUsd":"25"`)
	assertHistoryJSON(t, get("calendar/2024-06-09?"+query, account), `"openingUsd":"90"`, `"closingUsd":"100"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("performance?days=7", account), `"from":"2024-06-03"`, `"to":"2024-06-09"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+crossedMidnight, account), `"openingUsd":"100"`, `"closingUsd":"115"`, `"assetChangeUsd":"15"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+opening, account), `"openingUsd":"100"`, `"closingUsd":"100"`, `"assetChangeUsd":"0"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+early, account), `"openingUsd":null`, `"closingUsd":"120"`, `"assetChangeUsd":null`, `日初观测晚于本批采集`)
	assertHistoryJSON(t, get("calendar?month=2024-06&basis=latest&batchId="+early, account), `"recordedChangeSumUsd":"10"`, `"changeDays":1`)
	for _, unavailable := range []string{old, previousDay, uuid(), otherBatch} {
		assertHistoryJSON(t, get(dayPath+"&batchId="+unavailable, account), `"observedAt":null`, `"openingUsd":"100"`, `"closingUsd":null`, `"assetChangeUsd":null`)
	}
	assertHistoryJSON(t, get("performance?days=7&basis=latest&batchId="+old, account), `"closingUsd":"100"`, `"observedAt":null`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned), `"openingUsd":null`, `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+partial, other), `"closingUsd":null`, `"assetChangeUsd":null`, `"quality":"partial"`)
	assertHistoryJSON(t, get(dayPath, uuid()), `"observedAt":null`, `"openingUsd":null`, `"closingUsd":null`)
	for _, query := range []string{"basis=latest&batchId=", "basis=latest&batchId=x", "basis=day_close&batchId=" + pinned, "basis=latest&basis=latest"} {
		if rec := get("calendar/2024-06-10?"+query, account); rec.Code != 400 {
			t.Errorf("expected invalid query for %s: %d (%s)", query, rec.Code, rec.Body)
		}
	}
}

func assertHistoryJSON(t *testing.T, rec *httptest.ResponseRecorder, fragments ...string) {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("unexpected HTTP %d: %s", rec.Code, rec.Body)
	}
	for _, fragment := range fragments {
		if !strings.Contains(rec.Body.String(), fragment) {
			t.Errorf("missing %s from %s", fragment, rec.Body)
		}
	}
}
