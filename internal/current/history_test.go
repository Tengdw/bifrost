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

func TestHistoryUsesScopeRecordedAtEachDayClose(t *testing.T) {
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
	first, second := uuid(), uuid()
	start := time.Date(2025, 1, 4, 0, 0, 0, 0, beijing)
	now := start.AddDate(0, 0, 10)
	spot := AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}
	spotAndFunding := AccountMetadata{Provider: "binance", Scopes: []string{"spot", "funding"}}
	insert := func(day int, close bool, plan scopePlan, amounts map[string]int) {
		t.Helper()
		at := start.AddDate(0, 0, day)
		var boundary *time.Time
		if close {
			boundary = &at
		} else {
			at = at.Add(time.Hour)
		}
		batch := uuid()
		t.Cleanup(func() {
			for _, query := range []string{
				"DELETE FROM bifrost.current_items WHERE batch_id=$1",
				"DELETE FROM bifrost.current_runs WHERE batch_id=$1",
				"DELETE FROM bifrost.current_batches WHERE id=$1",
			} {
				if _, err := pool.Exec(ctx, query, batch); err != nil {
					t.Error(err)
				}
			}
		})
		var accounts []string
		for _, account := range []string{first, second} {
			if _, ok := plan[account]; ok {
				accounts = append(accounts, account)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,day_close_at,accounts,expected_scopes)
			VALUES($1,$2,$3,to_jsonb($4::text[]),$5)`, batch, at, boundary, accounts, plan); err != nil {
			t.Fatal(err)
		}
		for account, amount := range amounts {
			for _, wallet := range plan[account].Scopes {
				if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete)
					VALUES($1,$2,$3,'succeeded',$4,true)`, batch, account, wallet, at.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd)
				VALUES($1,$2,'spot','USD','USD','other',$3::integer,1)`, batch, account, amount); err != nil {
				t.Fatal(err)
			}
		}
	}
	firstOnly := scopePlan{first: spot}
	both := scopePlan{first: spot, second: spot}
	insert(0, true, firstOnly, map[string]int{first: 100})
	insert(1, true, firstOnly, map[string]int{first: 110})
	insert(2, true, both, map[string]int{first: 120, second: 1000})
	insert(3, true, both, map[string]int{first: 135, second: 1020})
	insert(4, true, both, map[string]int{first: 145})
	insert(4, false, scopePlan{second: spot}, map[string]int{second: 1040})
	insert(5, true, scopePlan{second: spot}, map[string]int{second: 1050})
	insert(6, true, scopePlan{second: spotAndFunding}, map[string]int{second: 1060})

	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{second}, nil }
	get := func(path string, selected ...string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.serveHistory(rec, httptest.NewRequest("GET", "/api/v1/"+path, nil), selected, now)
		return rec
	}
	assertHistoryJSON(t, get("calendar/2025-01-04"), `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("calendar/2025-01-05"), `"openingUsd":"110"`, `"closingUsd":"1120"`, `"assetChangeUsd":null`, differentDailyScopes)
	assertHistoryJSON(t, get("calendar/2025-01-06"), `"closingUsd":"1155"`, `"assetChangeUsd":"35"`)
	assertHistoryJSON(t, get("calendar/2025-01-07"), `"closingUsd":null`, `"assetChangeUsd":null`, "spot 未观察")
	assertHistoryJSON(t, get("calendar/2025-01-08"), `"openingUsd":null`, `"closingUsd":"1050"`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-09"), `"openingUsd":"1050"`, `"closingUsd":"1060"`, `"assetChangeUsd":null`, differentDailyScopes)
	assertHistoryJSON(t, get("calendar?month=2025-01"), `"recordedChangeSumUsd":null`, `"changeDays":2`, differentPeriodScopes)
	assertHistoryJSON(t, get("calendar/2025-01-05", first), `"closingUsd":"120"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("calendar/2025-01-04", second), `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-04", first, second), `"closingUsd":null`, `"assetChangeUsd":null`)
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
	accounts := []string{account, other}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id::text=ANY($1)", accounts); err != nil {
			t.Error(err)
		}
	})
	for _, id := range accounts {
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from)
			VALUES($1,$2,'synthetic',$3)`, id, "latest-history-"+id, yesterday); err != nil {
			t.Fatal(err)
		}
	}
	one := 1
	old := insert(yesterday, yesterday.Add(time.Second), &yesterday, account, 90, &one)
	previousDay := insert(today.Add(-10*time.Second), today.Add(-5*time.Second), nil, account, 500, &one)
	crossedMidnight := insert(today.Add(-5*time.Second), today.Add(45*time.Second), nil, account, 115, &one)
	opening := insert(today, today.Add(30*time.Second), &today, account, 100, &one)
	early := insert(today.Add(3*time.Second), today.Add(15*time.Second), nil, account, 120, &one)
	observed := today.Add(time.Hour + 15*time.Second)
	pinned := insert(today.Add(time.Hour), observed, nil, account, 110, &one)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_batches SET accounts=to_jsonb($2::text[]) WHERE id=$1", pinned, accounts); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,reason)
		VALUES($1,$2,'funding','failed','合成采集故障')`, pinned, other); err != nil {
		t.Fatal(err)
	}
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
	isolate := "&excludeUnhealthy=true"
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
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned), `"openingUsd":"100"`, `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+"&excludeUnhealthy=false"), `"closingUsd":null`)
	mainCard := httptest.NewRecorder()
	svc.Handler().ServeHTTP(mainCard, httptest.NewRequest("GET", "/api/v1/overview?basis=latest"+isolate, nil))
	assertHistoryJSON(t, mainCard, `"batchId":"`+pinned+`"`, `"totalUsd":"110"`, `"excludedAccountIds":["`+other+`"]`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+isolate), `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":"10"`, `"comparableAccountIds":["`+account+`"]`)
	assertHistoryJSON(t, get(dayPath+isolate), `"closingUsd":"110"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("performance?days=7&"+query+isolate), `"closingUsd":"110"`)
	assertHistoryJSON(t, get("calendar?month=2024-06&"+query+isolate), `"closingUsd":"110"`, `"recordedChangeSumUsd":"20"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+partial, other), `"closingUsd":null`, `"assetChangeUsd":null`, `"quality":"partial"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+partial+isolate, other), `"closingUsd":null`, `"quality":"partial"`, "X 150 单位缺价")
	assertHistoryJSON(t, get(dayPath+"&batchId="+partial+isolate), `"closingUsd":null`, `"quality":"unavailable"`)
	assertHistoryJSON(t, get(dayPath, uuid()), `"observedAt":null`, `"openingUsd":null`, `"closingUsd":null`)
	for _, query := range []string{"basis=latest&batchId=", "basis=latest&batchId=x", "basis=day_close&batchId=" + pinned, "basis=latest&basis=latest", "basis=latest&excludeUnhealthy=1", "basis=day_close&excludeUnhealthy=true"} {
		if rec := get("calendar/2024-06-10?"+query, account); rec.Code != 400 {
			t.Errorf("expected invalid query for %s: %d (%s)", query, rec.Code, rec.Body)
		}
	}

	// 手动刷新留下的一个钱包观测不构成完整账号。
	if _, err := pool.Exec(ctx, "DELETE FROM bifrost.current_runs WHERE batch_id=$1 AND wallet <> 'spot'", otherBatch); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+otherBatch+isolate), `"closingUsd":null`, `"quality":"unavailable"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+otherBatch+isolate, other), `"closingUsd":null`, `"quality":"partial"`, "funding 未观察")

	// 两边权益本身都完整，但只有日初纳入了另一账号。
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_batches SET accounts=to_jsonb($2::text[]) WHERE id=$1", opening, accounts); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete)
		SELECT $1,$2,wallet,'succeeded',observed_at,true FROM bifrost.current_runs WHERE batch_id=$1 AND account_id=$3`, opening, other, account); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+isolate), `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":null`, differentDailyScopes)
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+isolate, account), `"assetChangeUsd":"10"`)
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
