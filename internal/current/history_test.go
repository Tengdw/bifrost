package current

import (
	"bifrost/internal/exchange"
	"bifrost/internal/quantity"
	"context"
	"encoding/json"
	"github.com/shopspring/decimal"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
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

func TestHistoryUsesLastCompleteBatchWithinBeijingDay(t *testing.T) {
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
	insert := func(at time.Time, boundary *time.Time, usd int, lateWallet string) string {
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
		return batch
	}
	// Clean up fixtures while the pool is still in scope.
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id=$1", account); err != nil {
			t.Error(err)
		}
	})
	start := time.Date(2023, 5, 10, 0, 0, 0, 0, beijing)
	next := start.AddDate(0, 0, 1)
	midnight := next.AddDate(0, 0, 1)
	insert(start, &start, 100, "")
	insert(start.Add(23*time.Hour), nil, 125, "")
	unpriced := insert(start.Add(23*time.Hour+15*time.Minute), nil, 128, "")
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_items SET price_usd=NULL WHERE batch_id=$1", unpriced); err != nil {
		t.Fatal(err)
	}
	insert(start.Add(23*time.Hour+30*time.Minute), nil, 129, "funding")
	late := insert(next, &next, 130, "usdm")
	origin := insert(midnight, &midnight, 132, "")
	resume := insert(midnight.AddDate(0, 0, 1).Add(time.Hour), nil, 140, "")

	svc := NewService(ctx, pool, nil)
	handler := svc.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	selection := "?accountIds=" + account
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-09"+selection), `"openingUsd":null`, `"closingUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-10"+selection), `"openingUsd":null`, `"closingUsd":"125"`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-11"+selection), `"openingUsd":"125"`, `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-12"+selection), `"openingUsd":null`, `"closingUsd":"132"`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-13"+selection), `"openingUsd":"132"`, `"closingUsd":"140"`, `"assetChangeUsd":"8"`, `"pnlUsd":"8"`, `"returnRate":"0.0606060606060606"`, `"netFlowUsd":null`, `"returnMissingReason":null`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-14"+selection), `"openingUsd":"140"`, `"closingUsd":null`, `"pnlUsd":null`, `"returnRate":null`)
	assertHistoryJSON(t, get("/api/v1/calendar"+selection+"&month=2023-05"), `"recordedChangeSumUsd":"8"`, `"changeDays":1`, `"recordedPnlSumUsd":"8"`, `"pnlDays":1`)

	// 回补只改变历史估值，原观察时间不变，次日沿用同一个期初。
	at := midnight.Add(23*time.Hour + 45*time.Minute)
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.historical_estimates VALUES
		($1,$2,$3,$4,'spot','USD','USD',135,1,135,'synthetic','synthetic')`, at, origin, resume, account); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.historical_estimates WHERE origin_batch=$1", origin); err != nil {
			t.Error(err)
		}
	})
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-12"+selection), `"closingEstimatedAt":`, `"closingUsd":"135"`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-13"+selection), `"openingEstimatedAt":`, `"openingUsd":"135"`, `"assetChangeUsd":"5"`)
	// 已核对的人工回补仍优先，即使独立数量形成了缺价候选。
	manualAsset := "M" + strings.ToUpper(strings.ReplaceAll(account, "-", ""))
	historyWallet(t, pool, account, midnight, quantity.Holding{
		Identity: quantity.Identity{Key: manualAsset, Asset: manualAsset, InstrumentID: account},
		Quantity: decimal.NewFromInt(2), Class: "other",
	})
	svc.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(&http.Client{Transport: backfillTransport(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.Query().Get("symbol"), manualAsset) {
			t.Errorf("attempted to replace a verified manual estimate")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
	})}, nil))
	if err := svc.CheckClosingPrices(ctx, midnight.AddDate(0, 0, 1), false); err != nil {
		t.Fatal(err)
	}
	svc.IndependentSnapshots = true
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-12"+selection), `"manualEstimateAccountIds":["`+account+`"]`,
		`"closingUsd":"135"`, `"strictTotalUsd":null`, `"estimated":true`)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-13"+selection), `"openingUsd":"135"`)
	missingAccount := historyAccount(t, pool, start)
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-12"+selection+"&accountIds="+missingAccount),
		`"manualEstimateAccountIds":["`+account+`"]`, `"pricedSubtotalUsd":"135"`, `"closingUsd":null`)
	assertHistoryJSON(t, get("/api/v1/overview"+selection), `"independentSnapshots":true`, `"totalUsd":null`)
	svc.IndependentSnapshots = false
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd) VALUES($1,$2,'spot','extra','USD','other',2,1)`, origin, account); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get("/api/v1/calendar/2023-05-12"+selection), `"closingUsd":"134"`)

	// 旧币安采集可能在请求前记录时间，实际完成时已经超过窗口。
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_runs
		SET state='partial', quantity_complete=false, reason=$1
		WHERE batch_id=$2 AND wallet='spot'`, outsideObservationWindow, late); err != nil {
		t.Fatal(err)
	}
	history, err := svc.loadHistory(ctx, next, midnight, midnight.Add(time.Hour), []string{account})
	if err != nil {
		t.Fatal(err)
	}
	overview := history.overview(next)
	if overview.TotalUSD != nil || overview.Subtotal != nil {
		t.Fatalf("late spot value counted in historical subtotal: %+v", overview)
	}
}

func TestHistoryKeepsTheRecordedPortfolioAndExplicitSelection(t *testing.T) {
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
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id::text=ANY($1)", []string{first, second}); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from,disabled_at)
		VALUES($1,$2,'synthetic',$3,$4),($5,$6,'synthetic',$7,NULL)`,
		first, "history-scope-"+first, start, start.AddDate(0, 0, 5),
		second, "history-scope-"+second, start.AddDate(0, 0, 2)); err != nil {
		t.Fatal(err)
	}
	spot := AccountMetadata{Provider: "binance", Scopes: []string{"spot"}}
	spotAndFunding := AccountMetadata{Provider: "binance", Scopes: []string{"spot", "funding"}}
	insert := func(day int, offset time.Duration, plan scopePlan, amounts map[string]int) string {
		t.Helper()
		at := start.AddDate(0, 0, day).Add(offset)
		var boundary *time.Time
		if offset == 0 {
			boundary = &at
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
		accounts := slices.Sorted(maps.Keys(plan))
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,day_close_at,accounts,expected_scopes)
			VALUES($1,$2,$3,to_jsonb($4::text[]),$5)`, batch, at, boundary, accounts, plan); err != nil {
			t.Fatal(err)
		}
		for account, amount := range amounts {
			for _, wallet := range plan[account].Scopes {
				observed := at.Add(time.Second)
				if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete,payload)
					VALUES($1,$2,$3,'succeeded',$4,true,$5)`, batch, account, wallet, observed, binance.Result{ObservedAt: observed, Complete: true}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd)
				VALUES($1,$2,'spot','USD','USD','other',$3::integer,1)`, batch, account, amount); err != nil {
				t.Fatal(err)
			}
		}
		return batch
	}
	firstOnly := scopePlan{first: spot}
	secondOnly := scopePlan{second: spot}
	both := scopePlan{first: spot, second: spot}
	insert(0, 0, firstOnly, map[string]int{first: 100})
	insert(1, 0, firstOnly, map[string]int{first: 110})
	insert(2, 0, both, map[string]int{first: 120, second: 1000})
	pinned := insert(2, time.Hour, both, map[string]int{first: 125, second: 1005})
	// 只有显式选择第一个账号时，这次刷新才覆盖所选范围。
	insert(2, 2*time.Hour, firstOnly, map[string]int{first: 127})
	nextPinned := insert(3, 0, both, map[string]int{first: 135, second: 1020})
	// 两个账号都有当日完整观测，但它们来自不同批次。
	insert(4, 0, both, map[string]int{first: 145})
	insert(4, time.Hour, secondOnly, map[string]int{second: 1040})
	insert(4, 2*time.Hour, both, map[string]int{second: 1041})
	insert(5, 0, secondOnly, map[string]int{second: 1050})
	insert(6, 0, scopePlan{second: spotAndFunding}, map[string]int{second: 1060})

	svc := NewService(ctx, pool, nil)
	svc.AllAccounts = func(ctx context.Context) ([]string, error) {
		var enabled []string
		err := pool.QueryRow(ctx, `SELECT array_agg(id::text ORDER BY id::text) FROM bifrost.accounts
			WHERE id::text=ANY($1) AND disabled_at IS NULL`, []string{first, second}).Scan(&enabled)
		return enabled, err
	}
	get := func(path string, selected ...string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.serveHistory(rec, httptest.NewRequest("GET", "/api/v1/"+path, nil), selected, now)
		return rec
	}
	assertHistoryJSON(t, get("calendar/2025-01-04"), `"openingUsd":null`, `"closingUsd":"100"`)
	assertHistoryJSON(t, get("calendar/2025-01-05"), `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("calendar/2025-01-06"), `"openingUsd":"110"`, `"closingUsd":"1130"`, `"assetChangeUsd":"15"`,
		`"equityScopeChanged":true`, `"newAccountIds":["`+second+`"]`, `"comparableAccountIds":["`+first+`"]`, `"pnlUsd":"15"`, `"returnRate":"0.1363636363636364"`)
	assertHistoryJSON(t, get("calendar/2025-01-07"), `"openingUsd":"1130"`, `"closingUsd":"1155"`, `"assetChangeUsd":"25"`,
		`"equityScopeChanged":false`, `"newAccountIds":[]`)
	assertHistoryJSON(t, get("calendar/2025-01-08"), `"openingUsd":"1155"`, `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-09"), `"openingUsd":null`, `"closingUsd":"1050"`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-10"), `"openingUsd":"1050"`, `"closingUsd":"1060"`, `"assetChangeUsd":null`, `"equityScopeChanged":true`, differentDailyScopes)
	assertHistoryJSON(t, get("calendar?month=2025-01"), `"recordedChangeSumUsd":null`, `"changeDays":3`, `"recordedPnlSumUsd":null`, `"pnlDays":3`, differentPeriodScopes)
	assertHistoryJSON(t, get("calendar/2025-01-06", first), `"closingUsd":"127"`, `"assetChangeUsd":"17"`)
	assertHistoryJSON(t, get("calendar/2025-01-06", first, second), `"closingUsd":"1130"`, `"assetChangeUsd":"15"`, `"newAccountIds":["`+second+`"]`)
	assertHistoryJSON(t, get("calendar/2025-01-06", second), `"closingUsd":"1005"`, `"assetChangeUsd":null`, `"newAccountIds":["`+second+`"]`, noEstablishedAccounts)
	assertHistoryJSON(t, get("calendar/2025-01-08", first), `"closingUsd":"145"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("calendar/2025-01-08", second), `"closingUsd":"1041"`, `"assetChangeUsd":"21"`)
	assertHistoryJSON(t, get("calendar/2025-01-08", first, second), `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-05", second), `"closingUsd":null`, `"assetChangeUsd":null`)
	assertHistoryJSON(t, get("calendar/2025-01-05", first, second), `"closingUsd":null`, `"assetChangeUsd":null`)

	now = start.AddDate(0, 0, 3).Add(time.Hour)
	assertHistoryJSON(t, get("calendar/2025-01-07?basis=latest&batchId="+nextPinned, first, second), `"assetChangeUsd":"25"`, `"newAccountIds":[]`)
	now = start.AddDate(0, 0, 10)

	// 末日新增账号的全选权益范围已变化，当日仍可用老账号计算盈亏。
	insert(-6, 0, firstOnly, map[string]int{first: 80})
	insert(-5, 0, firstOnly, map[string]int{first: 90})
	now = start.AddDate(0, 0, 2).Add(3 * time.Hour)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.accounts SET disabled_at=NULL WHERE id=$1", first); err != nil {
		t.Fatal(err)
	}
	scopeChange := get("performance?days=7&basis=latest&batchId=" + pinned)
	var scopeChangeWindow historyWindow
	if err := json.Unmarshal(scopeChange.Body.Bytes(), &scopeChangeWindow); err != nil || scopeChangeWindow.PNL != nil || scopeChangeWindow.Return != nil ||
		!slices.Contains(scopeChangeWindow.Coverage.Reasons, differentPeriodScopes) || len(scopeChangeWindow.Days) != 7 {
		t.Fatalf("mixed full equity scope must leave window returns unknown: %v (%s)", err, scopeChange.Body)
	}
	joiningDay := scopeChangeWindow.Days[6]
	if joiningDay.ClosingUSD == nil || joiningDay.ClosingUSD.String() != "1130" || !joiningDay.EquityScopeChanged ||
		joiningDay.PNL == nil || joiningDay.PNL.String() != "15" || !slices.Equal(joiningDay.ComparableAccountIDs, []string{first}) ||
		!slices.Equal(joiningDay.NewAccountIDs, []string{second}) {
		t.Fatalf("joining day must preserve returns in the comparable scope: %+v", joiningDay)
	}
	now = start.AddDate(0, 0, 10)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.accounts SET disabled_at=$2 WHERE id=$1", first, start.AddDate(0, 0, 5)); err != nil {
		t.Fatal(err)
	}

	// 新 C 不参与比较，已建立基准的 B 仍必须有完整权益。
	third := uuid()
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'synthetic',$3)`,
		third, "history-scope-"+third, start.AddDate(0, 0, 4)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DELETE FROM bifrost.accounts WHERE id=$1", third); err != nil {
			t.Error(err)
		}
	})
	insert(4, 3*time.Hour, scopePlan{first: spot, second: spot, third: spot}, map[string]int{first: 146, third: 500})
	assertHistoryJSON(t, get("calendar/2025-01-08", first, second, third), `"assetChangeUsd":null`, `"newAccountIds":["`+third+`"]`, `"comparableAccountIds":[]`)

	// 缺价仅发生在新账号，历史仍按原有账号的最后一个完整同批快照计算。
	bindingDay := start.AddDate(0, 0, 2)
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_items i SET price_usd=NULL
		FROM bifrost.current_batches b WHERE b.id=i.batch_id AND i.account_id=$1 AND b.requested_at >= $2 AND b.requested_at < $3`,
		second, bindingDay, bindingDay.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get("calendar/2025-01-06"), `"closingUsd":null`, `"assetChangeUsd":"17"`, `"equityScopeChanged":true`,
		`"newAccountIds":["`+second+`"]`, `"netFlowUsd":null`, `"pnlUsd":"17"`, `"returnRate":"0.1545454545454545"`)
	assertHistoryJSON(t, get("calendar/2025-01-07", first, second), `"openingUsd":null`, `"closingUsd":"1155"`, `"assetChangeUsd":"8"`,
		`"newAccountIds":["`+second+`"]`, `"comparableAccountIds":["`+first+`"]`)
	// 补录时间晚于已有的实采记录，不能让同一账号再次成为新账号。
	if _, err := pool.Exec(ctx, `UPDATE bifrost.accounts SET enabled_from=$2 WHERE id=$1`, second, bindingDay.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get("calendar/2025-01-07", first, second), `"newAccountIds":["`+second+`"]`, `"assetChangeUsd":"8"`)

	now = bindingDay.Add(3 * time.Hour)
	query := "basis=latest&batchId=" + pinned
	rec := get("calendar/2025-01-06?"+query, first, second)
	assertHistoryJSON(t, rec, `"closingUsd":null`, `"assetChangeUsd":"15"`, `"equityScopeChanged":true`,
		`"openingUsd":null`, `"netFlowUsd":null`, `"pnlUsd":"15"`, `"returnRate":"0.1363636363636364"`)
	var detail dailySummary
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || !slices.Equal(detail.NewAccountIDs, []string{second}) ||
		!slices.Equal(detail.ComparableAccountIDs, []string{first}) {
		t.Fatalf("incorrect pinned day account IDs: %v (%s)", err, rec.Body)
	}
	for _, path := range []string{"performance?days=7&" + query, "calendar?month=2025-01&" + query} {
		rec := get(path, first, second)
		var window historyWindow
		if err := json.Unmarshal(rec.Body.Bytes(), &window); err != nil {
			t.Fatalf("invalid response for %s: %v", path, err)
		}
		index := slices.IndexFunc(window.Days, func(day dailySummary) bool { return day.Date == detail.Date })
		if index < 0 {
			t.Fatalf("missing binding day for %s: %s", path, rec.Body)
		}
		point := window.Days[index]
		if point.AssetChange == nil || !point.AssetChange.Equal(*detail.AssetChange) || point.PNL == nil || !point.PNL.Equal(*detail.PNL) ||
			point.ReturnRate == nil || !point.ReturnRate.Equal(*detail.ReturnRate) || point.EquityScopeChanged != detail.EquityScopeChanged ||
			!slices.Equal(point.NewAccountIDs, detail.NewAccountIDs) || !slices.Equal(point.ComparableAccountIDs, detail.ComparableAccountIDs) {
			t.Fatalf("binding day differs from detail for %s: %+v", path, point)
		}
	}

	// 连续两天仍缺相邻日完整估值时继续等待，后续首对完整估值才纳入。
	now = start.AddDate(0, 0, 10)
	if _, err := pool.Exec(ctx, `DELETE FROM bifrost.current_items i USING bifrost.current_batches b
		WHERE b.id=i.batch_id AND i.account_id=$1 AND b.requested_at=$2`, second, bindingDay.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_runs r SET state='failed',quantity_complete=false,observed_at=NULL
		FROM bifrost.current_batches b WHERE b.id=r.batch_id AND r.account_id=$1 AND b.requested_at=$2`, second, bindingDay.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get("calendar/2025-01-07", first, second), `"assetChangeUsd":"8"`, `"newAccountIds":["`+second+`"]`)
	assertHistoryJSON(t, get("calendar/2025-01-08", first, second), `"assetChangeUsd":"11"`, `"newAccountIds":["`+second+`"]`)
	assertHistoryJSON(t, get("calendar/2025-01-09", second), `"assetChangeUsd":"9"`, `"newAccountIds":[]`, `"comparableAccountIds":["`+second+`"]`)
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
	beforeYesterday := yesterday.AddDate(0, 0, -1)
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
			VALUES($1,$2,'synthetic',$3)`, id, "latest-history-"+id, beforeYesterday); err != nil {
			t.Fatal(err)
		}
	}
	one := 1
	// 另一个账号已经拥有历史可比权益。以后采集失败仍按老账号缺口处理。
	otherHistory := beforeYesterday.AddDate(0, 0, -30)
	for _, at := range []time.Time{otherHistory, otherHistory.AddDate(0, 0, 1)} {
		insert(at, at.Add(time.Second), nil, other, 950, &one)
	}
	old := insert(beforeYesterday, beforeYesterday.Add(time.Second), &beforeYesterday, account, 90, &one)
	previousDay := insert(today.Add(-10*time.Second), today.Add(-5*time.Second), nil, account, 100, &one)
	crossedMidnight := insert(today.Add(-5*time.Second), today.Add(45*time.Second), nil, account, 115, &one)
	midnight := insert(today, today.Add(30*time.Second), &today, account, 105, &one)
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
	assertHistoryJSON(t, day, `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":"10"`, `"netFlowUsd":null`, `"pnlUsd":"10"`, `"returnRate":"0.1"`)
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
	if period.PNL != nil || period.Return != nil || period.NetFlow != nil {
		t.Fatalf("missing window opening must leave aggregates unknown: %+v", period)
	}
	assertHistoryJSON(t, get("calendar?month=2024-06&"+query, account), `"recordedChangeSumUsd":"20"`, `"changeDays":2`, `"recordedPnlSumUsd":"20"`, `"pnlDays":2`, `"closingUsd":"110"`)
	assertHistoryJSON(t, get(dayPath, account), `"closingUsd":"125"`, `"assetChangeUsd":"25"`)
	assertHistoryJSON(t, get("calendar/2024-06-09?"+query, account), `"openingUsd":"90"`, `"closingUsd":"100"`, `"assetChangeUsd":"10"`)
	assertHistoryJSON(t, get("calendar/2024-06-10", account), `"observedAt":null`, `"closingUsd":null`)
	assertHistoryJSON(t, get("performance?days=7", account), `"from":"2024-06-03"`, `"to":"2024-06-09"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+crossedMidnight, account), `"openingUsd":"100"`, `"closingUsd":"115"`, `"assetChangeUsd":"15"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+midnight, account), `"openingUsd":"100"`, `"closingUsd":"105"`, `"assetChangeUsd":"5"`)
	assertHistoryJSON(t, get(dayPath+"&batchId="+early, account), `"openingUsd":"100"`, `"closingUsd":"120"`, `"assetChangeUsd":"20"`)
	assertHistoryJSON(t, get("calendar?month=2024-06&basis=latest&batchId="+early, account), `"recordedChangeSumUsd":"30"`, `"changeDays":2`)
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

	// 昨日收盘和今日采集的权益本身都完整，但只有昨日纳入了另一账号。
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_batches SET accounts=to_jsonb($2::text[]) WHERE id=$1", previousDay, accounts); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,quantity_complete)
		SELECT $1,$2,wallet,'succeeded',observed_at,true FROM bifrost.current_runs WHERE batch_id=$1 AND account_id=$3`, previousDay, other, account); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+isolate), `"openingUsd":"100"`, `"closingUsd":"110"`, `"assetChangeUsd":null`, differentDailyScopes)
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned+isolate, account), `"assetChangeUsd":"10"`)

	// 前一晚发起、午夜后才完成观察的批次归入新日。并发采集以实际观察时间排序。
	past := beforeYesterday.AddDate(0, 0, -2)
	insert(past.Add(-5*time.Second), past.Add(45*time.Second), nil, account, 70, &one)
	insert(past.Add(time.Second), past.Add(10*time.Second), nil, account, 60, &one)
	assertHistoryJSON(t, get("calendar/"+past.Format(dateLayout), account), `"closingUsd":"70"`, `"openingUsd":null`)
	assertHistoryJSON(t, get("calendar/"+past.AddDate(0, 0, -1).Format(dateLayout), account), `"closingUsd":null`)

	// 区间起点使用第一天之前的期末。中间缺日可保留缺口并按区间端点计算。
	insert(today.AddDate(0, 0, -91), today.AddDate(0, 0, -91).Add(time.Second), nil, account, 49, &one)
	openingBatches := make(map[int]string)
	for _, tc := range []struct {
		days, equity int
		pnl, rate    string
	}{{90, 50, "60", "1.2"}, {30, 100, "10", "0.1"}, {7, 80, "30", "0.375"}} {
		start := today.AddDate(0, 0, -tc.days)
		openingBatches[tc.days] = insert(start, start.Add(time.Second), nil, account, tc.equity, &one)
		path := "performance?days=" + strconv.Itoa(tc.days) + "&" + query
		rec := get(path, account)
		var window historyWindow
		if err := json.Unmarshal(rec.Body.Bytes(), &window); err != nil {
			t.Fatalf("decode %d-day performance: %v (%s)", tc.days, err, rec.Body)
		}
		if window.PNL == nil || window.PNL.String() != tc.pnl || window.Return == nil || window.Return.String() != tc.rate || window.NetFlow != nil ||
			len(window.Days) != tc.days || window.Days[0].PNL != nil || window.Coverage.Quality != "partial" || !slices.Equal(window.Coverage.Accounts, []string{account}) {
			t.Fatalf("incorrect %d-day interval: PNL=%v return=%v coverage=%+v", tc.days, window.PNL, window.Return, window.Coverage)
		}
	}
	assertHistoryJSON(t, get("calendar/2024-06-09?"+query, account), `"assetChangeUsd":"10"`, `"pnlUsd":"10"`)
	for _, tc := range []struct{ days, equity int }{{7, 0}, {30, -10}} {
		if _, err := pool.Exec(ctx, "UPDATE bifrost.current_items SET quantity=$2::integer WHERE batch_id=$1", openingBatches[tc.days], tc.equity); err != nil {
			t.Fatal(err)
		}
		path := "performance?days=" + strconv.Itoa(tc.days) + "&" + query
		rec := get(path, account)
		var window historyWindow
		if err := json.Unmarshal(rec.Body.Bytes(), &window); err != nil || window.PNL == nil || window.PNL.String() != strconv.Itoa(110-tc.equity) || window.Return != nil ||
			!slices.Contains(window.Coverage.Reasons, nonPositiveOpening) {
			t.Fatalf("nonpositive %d-day opening must preserve PNL: %v (%s)", tc.days, err, rec.Body)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_items SET quantity=0 WHERE batch_id=$1", previousDay); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned, account), `"openingUsd":"0"`, `"pnlUsd":"110"`, `"returnRate":null`, nonPositiveOpening)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_items SET quantity=-10 WHERE batch_id=$1", previousDay); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned, account), `"openingUsd":"-10"`, `"pnlUsd":"120"`, `"returnRate":null`, nonPositiveOpening)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_items SET quantity=110 WHERE batch_id=$1", previousDay); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, get(dayPath+"&batchId="+pinned, account), `"openingUsd":"110"`, `"pnlUsd":"0"`, `"returnRate":"0"`, `"returnMissingReason":null`)

	// 首尾范围相同，中途即使只留下缺价记录，也能确认钱包范围变过。
	middle := today.AddDate(0, 0, -5)
	changed := insert(middle, middle.Add(time.Second), nil, account, 85, nil)
	if _, err := pool.Exec(ctx, "UPDATE bifrost.current_batches SET expected_scopes=$2 WHERE id=$1", changed,
		scopePlan{account: {Provider: "binance", Scopes: []string{"spot"}}}); err != nil {
		t.Fatal(err)
	}
	rec := get("performance?days=7&"+query, account)
	var changedWindow historyWindow
	if err := json.Unmarshal(rec.Body.Bytes(), &changedWindow); err != nil || changedWindow.PNL != nil || changedWindow.Return != nil ||
		!slices.Contains(changedWindow.Coverage.Reasons, differentPeriodScopes) {
		t.Fatalf("mixed wallet scope must leave the interval unavailable: %v (%s)", err, rec.Body)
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
