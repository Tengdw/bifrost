package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/auth"
	"bifrost/internal/current"
	"bifrost/internal/historymigration"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReadonlySnapshotCutover(t *testing.T) {
	dsn := os.Getenv("BIFROST_CUTOVER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an empty isolated PostgreSQL cutover database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO bifrost.workspace_config(singleton,mode) VALUES(true,'readonly')")
	// A future-dated legacy batch is still part of the database being cut over.
	exec("INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes) VALUES(gen_random_uuid(),'2099-01-01','[]','{}')")
	files := t.TempDir()
	key := filepath.Join(files, "synthetic-key")
	if err := os.WriteFile(key, []byte("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MASTER_KEY_FILE", key)
	config := filepath.Join(files, "synthetic-config.json")
	if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIFROST_CONFIG_FILE", config)
	t.Setenv("BIFROST_DISABLE_AUTO_SYNC", "1")
	t.Setenv("BIFROST_SNAPSHOT_READ_MODE", "")
	t.Setenv("LONGBRIDGE_APP_KEY", "")
	t.Setenv("LONGBRIDGE_APP_SECRET", "")
	t.Setenv("LONGBRIDGE_ACCESS_TOKEN", "")

	exec("DELETE FROM bifrost.schema_migrations WHERE name='001_snapshot.sql'")
	if _, err := workspace(ctx, pool, "readonly"); err == nil || !strings.Contains(err.Error(), "migration ledger") {
		t.Fatalf("missing migration must block startup: %v", err)
	}
	exec("INSERT INTO bifrost.schema_migrations(name) VALUES ('001_snapshot.sql')")
	pending, err := historymigration.New(pool).VerifyAll(ctx)
	if err != nil || pending.Pending != 1 {
		t.Fatalf("manual verification must detect pending history: %+v %v", pending, err)
	}

	market := &cutoverMarket{}
	market.quantity.Store(2)
	originalTransport := http.DefaultTransport
	http.DefaultTransport = holdingsRetryTransport(market.reply)
	defer func() { http.DefaultTransport = originalTransport }()
	const origin = "https://cutover.example"
	const password = "temporary-synthetic-cutover"
	if err := auth.SetAdmin(ctx, pool, "cutover", password, false); err != nil {
		t.Fatal(err)
	}
	authentication, err := auth.New(pool, origin)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := servingConfig(8080, "", origin)
	if err != nil {
		t.Fatal(err)
	}
	var app http.Handler
	var cookies []*http.Cookie
	start := func(mode string) context.CancelFunc {
		t.Helper()
		t.Setenv("BIFROST_SNAPSHOT_READ_MODE", mode)
		runCtx, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		api, err := workspace(runCtx, pool, "readonly")
		if err != nil {
			stop()
			t.Fatal(err)
		}
		app = applicationHandler(authentication.Require(api), authentication.Handler(), cfg)
		return func() {
			stop()
			// A new workspace start waits for the prior process to release its lock.
			waitCutover(t, ctx, func() (bool, string) {
				var released bool
				err := pool.QueryRow(ctx, `SELECT NOT EXISTS(
					SELECT 1 FROM pg_locks WHERE locktype='advisory' AND objid=1578283632
						AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`).Scan(&released)
				return released, fmt.Sprint(err)
			})
		}
	}
	request := func(method, path, body string, status int, parts ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, origin+path, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		for _, part := range parts {
			if !strings.Contains(w.Body.String(), part) {
				t.Fatalf("%s: missing %q in %s", path, part, w.Body)
			}
		}
		return w
	}

	stop := start("")
	stop()
	stop = start("legacy")
	request("GET", "/api/v1/capabilities", "", 401)
	request("GET", "/api/v1/sync/progress", "", 401)
	const priceHistory = "/api/v1/sync/price-history?instrument=crypto%3ABTC&scope=shared"
	request("GET", priceHistory, "", 401)
	cookies = request("POST", "/api/v1/auth/login", `{"username":"cutover","password":"`+password+`"}`, 204).Result().Cookies()
	request("GET", "/api/v1/capabilities", "", 200, `"independentSnapshots":false`)
	request("GET", "/api/v1/sync/progress", "", 200, `"quantity":{"targetAt":null,"total":0`, `"prices":{"targetAt":null,"total":0`)
	request("GET", priceHistory, "", 200, `"rows":[]`)
	request("GET", "/api/v1/sync/progress?accountIds=invalid", "", 400, `"invalid_account"`)
	request("GET", "/api/v1/sync/progress?wallet=spot", "", 400, `"invalid_query"`)
	request("GET", "/api/v1/valuation?basis=latest", "", 404)
	bound := request("POST", "/api/v1/accounts", `{"provider":"binance","alias":"cutover fixture","apiKey":"fixture","apiSecret":"fixture-only"}`, 201)
	var a struct{ ID string }
	if err := json.Unmarshal(bound.Body.Bytes(), &a); err != nil || a.ID == "" {
		t.Fatal("invalid fixture account", err)
	}
	stop()

	beijing := time.FixedZone("Asia/Shanghai", 8*60*60)
	today := time.Now().In(beijing)
	day := time.Date(today.Year(), today.Month(), today.Day()-1, 0, 0, 0, 0, beijing)
	prior := day.AddDate(0, 0, -1)
	previous := prior.Add(23*time.Hour + 30*time.Minute)
	startGap := day.Add(23*time.Hour + 30*time.Minute)
	endGap := day.Add(23*time.Hour + 50*time.Minute)
	manualAt := day.Add(23*time.Hour + 45*time.Minute)
	exec("UPDATE bifrost.accounts SET enabled_from=$2 WHERE id=$1", a.ID, previous.Add(-time.Hour))
	insertBatch := func(at time.Time, quantity, price int) string {
		t.Helper()
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
			VALUES(gen_random_uuid(),$1,jsonb_build_array($2::text),jsonb_build_object($2::text,
			jsonb_build_object('provider','binance','scopes',jsonb_build_array('spot')))) RETURNING id::text`, at, a.ID).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state,observed_at,payload,quantity_complete)
			VALUES($1,$2,'spot','succeeded',$3,'{"Complete":true}',true)`, id, a.ID, at)
		exec(`INSERT INTO bifrost.current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd,usd_value,quote_info)
			VALUES($1,$2,'spot','BTC','BTC','other',$3::integer,$4::integer,$3::integer*$4::integer,
			jsonb_build_object('source','cutover fixture','path','BTC/USD','pricedAt',$5::timestamptz))`, id, a.ID, quantity, price, at)
		return id
	}
	insertBatch(previous, 2, 10)
	originBatch := insertBatch(startGap, 2, 12)
	// A failed final batch leaves the manual estimate based on the last complete batch.
	endBatch := insertBatch(endGap, 3, 13)
	exec(`UPDATE bifrost.current_runs SET state='partial',quantity_complete=false,payload='{}'
		WHERE batch_id=$1`, endBatch)
	exec(`INSERT INTO bifrost.historical_estimates VALUES($1,$2,$3,$4,'spot','BTC','BTC',2,15,30,'manual fixture','cutover fixture')`,
		manualAt, originBatch, endBatch, a.ID)
	exec(`INSERT INTO bifrost.trade_coverage(account_id,wallet,started_at,through_at) VALUES($1,'spot',$2,$3)`, a.ID, previous, endGap)
	selection := "?accountIds=" + a.ID
	datePath := "/api/v1/calendar/" + day.Format("2006-01-02") + selection
	replayPath := "/api/v1/replay?" + (url.Values{"wallet": {"spot"}, "accountId": {a.ID}, "asset": {"BTC"},
		"from": {previous.Add(time.Second).Format(time.RFC3339)}, "to": {manualAt.Add(time.Second).Format(time.RFC3339)}}).Encode()
	stop = start("legacy")
	baseline := request("GET", datePath, "", 200, `"closingUsd":"30"`, `"closingEstimatedAt":`).Body.String()
	replay := request("GET", replayPath, "", 200, `"quantity":"2"`).Body.String()
	stop()

	converted, err := historymigration.New(pool).Migrate(ctx, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), 0, nil)
	if err != nil || converted != 4 {
		t.Fatalf("migrate legacy batches: %d %v", converted, err)
	}
	stop = start("")
	request("GET", "/api/v1/capabilities", "", 200, `"independentSnapshots":true`)
	request("GET", datePath, "", 200, `"independentSnapshots":true`, `"closingUsd":"30"`, `"pnlUsd":"10"`, `"returnRate":"0.5"`)
	request("GET", "/api/v1/valuation?basis=latest&accountIds="+a.ID, "", 200, `"valuationId":`)
	refresh := func(state string) string {
		t.Helper()
		w := request("POST", "/api/v1/refresh", `{"accountIds":["`+a.ID+`"],"scopes":["spot"]}`, 202)
		var tasks []current.Task
		if err := json.Unmarshal(w.Body.Bytes(), &tasks); err != nil || len(tasks) != 1 {
			t.Fatal("invalid refresh response", err)
		}
		batchPath := "/api/v1/sync/" + tasks[0].Batch
		path := batchPath + "/observations"
		waitCutover(t, ctx, func() (bool, string) {
			got := request("GET", path, "", 200, `"batchId":"`+tasks[0].Batch+`"`, `"targetAt":`).Body.String()
			var observations struct {
				Quantities []struct{ State string }
				Prices     []struct{ Instrument, State string }
			}
			if err := json.Unmarshal([]byte(got), &observations); err != nil {
				t.Fatal(err)
			}
			var latest []current.Task
			batchStatus := request("GET", batchPath, "", 200)
			if err := json.Unmarshal(batchStatus.Body.Bytes(), &latest); err != nil {
				t.Fatal(err)
			}
			if len(latest) != 1 || latest[0].State == "running" || len(observations.Quantities) != 1 || observations.Quantities[0].State != state {
				return false, got + batchStatus.Body.String()
			}
			for _, price := range observations.Prices {
				if price.Instrument == "crypto:BTC" && price.State == "succeeded" {
					return true, ""
				}
			}
			return false, got
		})
		return path
	}
	refresh("complete")
	progress := request("GET", "/api/v1/sync/progress"+selection, "", 200,
		`"quantity":{"targetAt":"`, `"prices":{"targetAt":"`, `"total":1,"succeeded":1`)
	if got := progress.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("collection progress Cache-Control = %q", got)
	}
	market.quantity.Store(0)
	failed := refresh("failed")
	request("GET", "/api/v1/valuation?basis=latest&accountIds="+a.ID, "", 200, `"pricedSubtotalUsd":"40"`)
	request("GET", "/api/v1/sync/diagnostics", "", 200, `"consecutiveFailures":1`)
	stop()

	stop = start("legacy")
	request("GET", "/api/v1/capabilities", "", 200, `"independentSnapshots":false`)
	request("GET", "/api/v1/valuation?basis=latest", "", 404)
	if got := request("GET", datePath, "", 200).Body.String(); got != baseline {
		t.Fatal("legacy calendar with manual estimate changed after cutover")
	}
	market.quantity.Store(4)
	recovered := refresh("complete")
	request("GET", failed, "", 200, `"state":"failed"`)
	stop()

	t.Setenv("BIFROST_DISABLE_AUTO_SYNC", "0")
	stop = start("independent")
	request("GET", "/api/v1/capabilities", "", 200, `"independentSnapshots":true`)
	request("GET", recovered, "", 200, `"state":"complete"`)
	request("GET", failed, "", 200, `"state":"failed"`)
	request("GET", "/api/v1/valuation?basis=latest&accountIds="+a.ID, "", 200, `"pricedSubtotalUsd":"80"`)
	waitCutover(t, ctx, func() (bool, string) {
		got := request("GET", "/api/v1/calendar/"+prior.Format("2006-01-02")+selection, "", 200).Body.String()
		return strings.Contains(got, `"closingUsd":"50"`) && strings.Contains(got, `"backfilledPriceSources":`), got
	})
	request("GET", datePath, "", 200, `"closingUsd":"30"`, `"pnlUsd":"-20"`, `"returnRate":"-0.4"`,
		`"comparableAccountIds":["`+a.ID+`"]`, `"netFlowUsd":null`)
	if got := request("GET", replayPath, "", 200).Body.String(); got != replay {
		t.Fatal("historical replay changed after read switches and automatic backfill")
	}
	stop()
	t.Log("cutover, fault, rollback, dual-write recovery, re-cutover, automatic close backfill and replay passed")

	exec("UPDATE bifrost.current_items SET usd_value=99 WHERE batch_id=$1", originBatch)
	summary, err := historymigration.New(pool).VerifyAll(ctx)
	if err != nil || summary.Differences != 1 {
		t.Fatalf("manual verification must detect the discrepancy: %+v %v", summary, err)
	}
	stop = start("independent")
	stop()
}

func waitCutover(t *testing.T, ctx context.Context, poll func() (bool, string)) {
	t.Helper()
	for {
		ok, detail := poll()
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("cutover condition did not settle:", detail)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

type cutoverMarket struct{ quantity atomic.Int64 }

func (m *cutoverMarket) reply(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/api/v3/time", "/fapi/v1/time":
		body = fmt.Sprintf(`{"serverTime":%d}`, time.Now().UnixMilli())
	case "/sapi/v1/account/apiRestrictions":
		body = `{"enableReading":true,"enableWithdrawals":false,"enableInternalTransfer":false,"enableMargin":false,"enableFutures":false,"permitsUniversalTransfer":false,"enableVanillaOptions":false,"enableSpotAndMarginTrading":false}`
	case "/api/v3/account":
		if n := m.quantity.Load(); n > 0 {
			body = fmt.Sprintf(`{"uid":12,"balances":[{"asset":"BTC","free":"%d","locked":"0"}]}`, n)
		} else {
			return holdingsReply(401, `{"code":-2015}`)
		}
	case "/api/v3/exchangeInfo":
		body = `{"symbols":[{"symbol":"USDTUSD","baseAsset":"USDT","quoteAsset":"USD","status":"TRADING","isSpotTradingAllowed":true},{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":true}]}`
	case "/api/v3/ticker/bookTicker":
		body = `[{"symbol":"USDTUSD","bidPrice":"0.8","askPrice":"0.8","bidQty":"1","askQty":"1"},{"symbol":"BTCUSDT","bidPrice":"25","askPrice":"25","bidQty":"1","askQty":"1"}]`
	case "/api/v3/klines":
		query := req.URL.Query()
		prices := map[string]string{"USDTUSD": "0.8", "BTCUSDT": "31.25"}
		if price := prices[query.Get("symbol")]; price != "" {
			body = fmt.Sprintf(`[[%s,"1","1","1","%s","1",%s,"1",1,"1","1","1"]]`,
				query.Get("startTime"), price, query.Get("endTime"))
		} else {
			body = "[]"
		}
	default:
		return holdingsReply(401, `{"code":-2015}`)
	}
	return holdingsReply(200, body)
}
