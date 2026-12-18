package current

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/auth"
	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestProtectedCollectionPriceDetails(t *testing.T) {
	ctx := t.Context()
	url := os.Getenv("BIFROST_PRICE_DETAILS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires dedicated isolated PostgreSQL for price details")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const origin = "https://bifrost.test"
	const password = "synthetic-price-details-password"
	authentication, err := auth.New(pool, origin)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetAdmin(ctx, pool, "price-details", password, false); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, origin+"/api/v1/auth/login",
		strings.NewReader(`{"username":"price-details","password":"`+password+`"}`))
	login.Header.Set("Origin", origin)
	signedIn := httptest.NewRecorder()
	authentication.Handler().ServeHTTP(signedIn, login)
	if signedIn.Code != http.StatusNoContent {
		t.Fatalf("login: HTTP %d %s", signedIn.Code, signedIn.Body)
	}
	service := NewService(ctx, pool, nil)
	app := authentication.Require(service.Handler())
	get := func(query string, signed bool, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, origin+"/api/v1/sync/"+query, nil)
		if signed {
			for _, cookie := range signedIn.Result().Cookies() {
				r.AddCookie(cookie)
			}
		}
		app.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s: HTTP %d %s", query, w.Code, w.Body)
		}
		return w.Body.String()
	}

	const details = "progress?includePriceDetails=true"
	get(details, false, http.StatusUnauthorized)
	if body := get(details, true, http.StatusOK); !strings.Contains(body, `"details":[]`) || !strings.Contains(body, `"targetAt":null`) {
		t.Fatalf("empty round: %s", body)
	}
	get("progress?includePriceDetails=true&includePriceDetails=false", true, http.StatusBadRequest)
	target := time.Date(2199, 12, 1, 8, 0, 0, 0, time.UTC)
	previous := target.Add(-15 * time.Minute)
	oldMarket := previous.Add(-time.Minute)
	collected := previous.Add(time.Second)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{"collection_price_tasks", "price_observations", "price_observation_failures"} {
			if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost."+table+" WHERE target_at IN ($1,$2)", target, previous); err != nil {
				t.Error(err)
			}
		}
	})
	exec(`INSERT INTO bifrost.collection_price_tasks
		(target_at,instrument,started_at,state,reason,diagnostic_retry_count,diagnostic_retry_reason,okx_fallback_state)
		VALUES ($1,'legacy:us_equity:MU',$1,'succeeded',NULL,NULL,NULL,NULL),
			($2,'legacy:us_equity:MU',$2,'failed','credential=synthetic-unsafe',2,'timeout',NULL),
			($2,'crypto:BTC',$2,'failed','no_eligible_market_quote',NULL,NULL,'succeeded'),
			($2,'crypto:SOL',$2,'running',NULL,NULL,NULL,NULL)`, previous, target)
	write := func(obs priceobservations.Observation) {
		t.Helper()
		if ok, err := priceobservations.NewStore(pool).Write(ctx, obs); !ok || err != nil {
			t.Fatalf("write synthetic observation: %v %v", ok, err)
		}
	}
	stock := priceobservations.Key{Instrument: "legacy:us_equity:MU", Scope: priceobservations.Shared}
	quote := collection.Quote{Price: decimal.RequireFromString("103.000000001"), Source: "合成长桥盘后", Path: "MU/USD",
		PricedAt: oldMarket, ReceivedAt: collected, TradingDay: "2199-11-30", ValidBefore: target.Add(time.Hour), SourceSession: "post_market", EquityFallback: collection.EquityMarketClosed}.WithUSDBasis("us_equity")
	write(priceobservations.Observation{Key: stock, TargetAt: previous, AttemptedAt: collected.Add(-time.Second), Origin: priceobservations.Live, Quote: &quote})
	write(priceobservations.Observation{Key: stock, TargetAt: target, AttemptedAt: target.Add(time.Second), Origin: priceobservations.Live, Reason: priceobservations.SourceFailed})
	write(priceobservations.Observation{Key: stock, TargetAt: target, AttemptedAt: target.Add(time.Hour), Origin: priceobservations.Backfill, Quote: &quote})
	fxMarket := target.Add(-4 * time.Minute)
	btc := priceobservations.Key{Instrument: "crypto:BTC", Scope: priceobservations.OKXFallback}
	spot := collection.Quote{Source: "合成 OKX", Path: "BTC/USDT × USDT/USD", Basis: &collection.PriceBasis{
		Market: "okx_spot", Currency: "USDT", Price: decimal.RequireFromString("100.000000001"), PricedAt: target, ReceivedAt: target.Add(time.Second),
		FX: &collection.FXBasis{Currency: "USDT", Rate: decimal.RequireFromString("1.02"), Source: "fixture", Market: "binance_spot", PricedAt: fxMarket, ReceivedAt: target.Add(3 * time.Second)},
	}}
	write(priceobservations.Observation{Key: btc, TargetAt: target, AttemptedAt: target, Origin: priceobservations.Live, Quote: &spot})

	type price struct {
		PriceUSD              string
		Source                string
		SourceSession         *string
		EquityFallback        *string
		MarketAt, CollectedAt time.Time
	}
	type detail struct {
		Instrument, Scope, Status, Reason string
		Price, PreviousSuccess            *price
		CollectedAt                       *time.Time
		RetryCount                        *int
		RetryReason                       string
	}
	read := func(query string) (time.Time, []detail) {
		t.Helper()
		body := get(query, true, http.StatusOK)
		var result struct {
			Prices struct {
				TargetAt                          time.Time
				Total, Failed, Succeeded, Running int
				Details                           []detail
			}
		}
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		p := result.Prices
		if !p.TargetAt.Equal(target) || p.Total != 4 || p.Failed != 2 || p.Succeeded != 1 || p.Running != 1 ||
			len(p.Details) != p.Total || strings.Contains(body, "synthetic-unsafe") {
			t.Fatalf("round details: %s", body)
		}
		return p.TargetAt, p.Details
	}
	for _, query := range []string{details, details + "&accountIds=" + uuid()} {
		_, rows := read(query)
		btcShared, btcOKX, sol, mu := rows[0], rows[1], rows[2], rows[3]
		if btcShared.Instrument != "crypto:BTC" || btcShared.Scope != "shared" || btcShared.Status != "failed" ||
			btcShared.Price != nil || btcShared.PreviousSuccess != nil || btcShared.CollectedAt != nil {
			t.Fatalf("never successful: %+v", btcShared)
		}
		if btcOKX.Scope != "okx_usdt_fallback" || btcOKX.Status != "succeeded" || btcOKX.Price == nil ||
			btcOKX.CollectedAt == nil || !btcOKX.CollectedAt.Equal(target.Add(3*time.Second)) ||
			!btcOKX.Price.CollectedAt.Equal(target.Add(3*time.Second)) || !btcOKX.Price.MarketAt.Equal(fxMarket) || btcOKX.Price.PriceUSD != "102.00000000102" || btcOKX.Price.SourceSession != nil || btcOKX.Price.EquityFallback != nil || btcOKX.PreviousSuccess != nil {
			t.Fatalf("OKX live price: %+v", btcOKX)
		}
		if sol.Status != "running" || sol.Price != nil || sol.RetryCount != nil {
			t.Fatalf("running without acquired price: %+v", sol)
		}
		p := mu.PreviousSuccess
		if mu.Instrument != stock.Instrument || mu.Status != "failed" || mu.Price != nil ||
			mu.Reason != "price_source_failed" || mu.RetryCount == nil || *mu.RetryCount != 2 || mu.RetryReason != "timeout" ||
			mu.CollectedAt == nil || !mu.CollectedAt.Equal(target.Add(time.Second)) ||
			p == nil || p.PriceUSD != "103.000000001" || p.Source != "合成长桥盘后" ||
			p.SourceSession == nil || *p.SourceSession != "post_market" ||
			p.EquityFallback == nil || *p.EquityFallback != "market_closed" || !p.MarketAt.Equal(oldMarket) || !p.CollectedAt.Equal(collected) {
			t.Fatalf("failure with prior successful price: %+v (previous %+v)", mu, p)
		}
	}
	pricesOnly := details + "&pricesOnly=true"
	get(pricesOnly, false, http.StatusUnauthorized)
	get(pricesOnly+"&accountIds="+uuid(), true, http.StatusBadRequest)
	get(pricesOnly+"&pricesOnly=false", true, http.StatusBadRequest)
	get("progress?quantityOnly=true", false, http.StatusUnauthorized)
	get(pricesOnly+"&quantityOnly=true", true, http.StatusBadRequest)
	get(details+"&quantityOnly=true", true, http.StatusBadRequest)
	get("progress?quantityOnly=true&quantityOnly=false", true, http.StatusBadRequest)
	t.Run("selected quantity remains readable when prices fail", func(t *testing.T) {
		account, batch := uuid(), uuid()
		exec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,target_at)
            VALUES($1,$2,to_jsonb($3::text[]),$2)`, batch, target, []string{account})
		defer exec("DELETE FROM bifrost.current_batches WHERE id=$1", batch)
		exec(`INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state)
            VALUES($1,$2,'spot','complete')`, batch, account)
		defer exec("DELETE FROM bifrost.current_runs WHERE batch_id=$1", batch)
		// Only the dedicated synthetic test database has its price table renamed.
		exec("ALTER TABLE bifrost.collection_price_tasks RENAME TO unavailable_price_tasks")
		defer exec("ALTER TABLE bifrost.unavailable_price_tasks RENAME TO collection_price_tasks")
		selected := "progress?accountIds=" + account
		get(selected, true, http.StatusServiceUnavailable)
		body := get(selected+"&quantityOnly=true", true, http.StatusOK)
		var response struct {
			Quantity collectionRoundProgress
			Prices   priceRoundProgress
		}
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatal(err)
		}
		if response.Quantity.TargetAt == nil || !response.Quantity.TargetAt.Equal(target) ||
			response.Quantity.Total != 1 || response.Quantity.Succeeded != 1 || response.Prices != (priceRoundProgress{}) {
			t.Fatalf("quantity-only round = %+v", response)
		}
	})
	t.Run("workspace prices without quantity scope", func(t *testing.T) {
		service.AllAccounts = func(context.Context) ([]string, error) {
			return nil, errors.New("synthetic quantity read failure")
		}
		defer func() { service.AllAccounts = nil }()
		get(details, true, http.StatusServiceUnavailable)
		_, rows := read(pricesOnly)
		if rows[3].Instrument != stock.Instrument {
			t.Fatalf("workspace prices: %+v", rows)
		}
		var response struct{ Quantity collectionRoundProgress }
		if err := json.Unmarshal([]byte(get(pricesOnly, true, http.StatusOK)), &response); err != nil || response.Quantity != (collectionRoundProgress{}) {
			t.Fatalf("price-only quantity round = %+v, %v", response.Quantity, err)
		}
	})
	if body := get("progress", true, http.StatusOK); strings.Contains(body, `"details"`) {
		t.Fatalf("unsolicited price details: %s", body)
	}
	{
		const shared = "price-history?instrument=legacy%3Aus_equity%3AMU&scope=shared"
		asOf := time.Date(2199, 12, 1, 9, 0, 0, 0, time.UTC)
		service.now = func() time.Time { return asOf }
		get(shared, false, http.StatusUnauthorized)
		get(shared+"&accountIds="+uuid(), true, http.StatusBadRequest)
		get(shared+"&scope=shared", true, http.StatusBadRequest)
		get("price-history?instrument=unsafe&scope=other", true, http.StatusBadRequest)

		edge := asOf.Add(-24 * time.Hour)
		outside, future := edge.Add(-15*time.Minute), asOf.Add(time.Minute)
		exec(`INSERT INTO bifrost.collection_price_tasks
			(target_at,instrument,started_at,state,okx_fallback_state)
			VALUES ($1,'legacy:us_equity:MU',$1,'succeeded',NULL),
				($2,'legacy:us_equity:MU',$2,'succeeded',NULL),
				($3,'legacy:us_equity:MU',$3,'succeeded',NULL),
				($4,'legacy:us_equity:MU',$4,'failed','failed'),
				($4,'fixture unsupported symbol',$4,'failed',NULL)`, edge, outside, future, asOf)
		t.Cleanup(func() {
			for _, table := range []string{"collection_price_tasks", "price_observations"} {
				if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost."+table+" WHERE target_at IN ($1,$2,$3,$4) AND instrument IN ($5,'fixture unsupported symbol')", edge, outside, future, asOf, stock.Instrument); err != nil {
					t.Error(err)
				}
			}
		})
		edgeQuote := quote
		edgeQuote.EquityFallback = collection.EquityNoTrades
		edgeQuote.PricedAt, edgeQuote.ReceivedAt = edge.Add(-time.Minute), edge.Add(time.Second)
		edgeQuote = edgeQuote.WithUSDBasis("us_equity")
		write(priceobservations.Observation{Key: stock, TargetAt: edge, AttemptedAt: edge, Origin: priceobservations.Live, Quote: &edgeQuote})

		type historyRow struct {
			detail
			TargetAt time.Time
		}
		readHistory := func(path string) []historyRow {
			t.Helper()
			body := get(path, true, http.StatusOK)
			var response struct {
				AsOf time.Time
				Rows []historyRow
			}
			if err := json.Unmarshal([]byte(body), &response); err != nil {
				t.Fatal(err)
			}
			if !response.AsOf.Equal(asOf) || response.Rows == nil || strings.Contains(body, "synthetic-unsafe") {
				t.Fatalf("history response: %s", body)
			}
			return response.Rows
		}
		rows := readHistory(shared)
		if len(rows) != 4 {
			t.Fatalf("want four rounds (including both window boundaries), got %+v", rows)
		}
		for i, want := range []time.Time{asOf, target, previous, edge} {
			if !rows[i].TargetAt.Equal(want) || rows[i].Scope != "shared" {
				t.Fatalf("history row %d: %+v", i, rows[i])
			}
		}
		if failed := rows[1]; failed.Status != "failed" || failed.Price != nil ||
			failed.Reason != "price_source_failed" || failed.RetryCount == nil || *failed.RetryCount != 2 ||
			failed.RetryReason != "timeout" || failed.CollectedAt == nil || !failed.CollectedAt.Equal(target.Add(time.Second)) {
			t.Fatalf("original failure after backfill: %+v", failed)
		}
		for i, expectedMarket := range []time.Time{oldMarket, edgeQuote.PricedAt} {
			p := rows[i+2].Price
			if p == nil || p.PriceUSD != "103.000000001" || p.Source != "合成长桥盘后" ||
				p.EquityFallback == nil || *p.EquityFallback != []string{"market_closed", "session_no_trades"}[i] ||
				!p.MarketAt.Equal(expectedMarket) || !p.CollectedAt.Equal(expectedMarket.Add(time.Minute+time.Second)) {
				t.Fatalf("same-price observation with distinct times: %+v", p)
			}
		}
		fallback := readHistory(strings.Replace(shared, "scope=shared", "scope=okx_usdt_fallback", 1))
		if len(fallback) != 1 || fallback[0].Scope != "okx_usdt_fallback" || !fallback[0].TargetAt.Equal(asOf) {
			t.Fatalf("isolated fallback: %+v", fallback)
		}
		okxHistory := readHistory("price-history?instrument=crypto%3ABTC&scope=okx_usdt_fallback")
		if len(okxHistory) != 1 || okxHistory[0].Price == nil ||
			!okxHistory[0].Price.MarketAt.Equal(fxMarket) || !okxHistory[0].Price.CollectedAt.Equal(target.Add(3*time.Second)) {
			t.Fatalf("OKX history lost conversion times: %+v", okxHistory)
		}

		if empty := readHistory("price-history?instrument=crypto%3AEMPTY&scope=shared"); len(empty) != 0 {
			t.Fatalf("empty instrument: %+v", empty)
		}
		const masked = "unknown_instrument:838e8050f1470e4a"
		hidden := readHistory("price-history?instrument=" + masked + "&scope=shared")
		if len(hidden) != 1 || hidden[0].Instrument != masked || hidden[0].Status != "failed" {
			t.Fatalf("redacted instrument: %+v", hidden)
		}
	}
	closedPool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	closedPool.Close()
	app = authentication.Require(NewService(ctx, closedPool, nil).Handler())
	get(details, true, http.StatusServiceUnavailable)
	get("price-history?instrument=crypto%3ABTC&scope=shared", true, http.StatusServiceUnavailable)
}

func TestRefreshReportsOnlyPersistedWorkspacePriceRound(t *testing.T) {
	dsn := os.Getenv("BIFROST_PRICE_DETAILS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires dedicated isolated PostgreSQL for price details")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	target := time.Date(2026, 7, 11, 15, 45, 0, 0, time.UTC)
	priceTarget := target.Add(15 * time.Minute)
	var clock atomic.Int64
	clock.Store(target.Unix())
	account := historyAccount(t, pool, target.Add(-time.Hour))
	started, done := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(ctx)
	svc := NewService(ctx, pool, func(ctx context.Context, _, _ string, _ *collection.PriceBook) (collection.Result, error) {
		close(started)
		<-ctx.Done()
		close(done)
		return collection.Result{}, ctx.Err()
	})
	t.Cleanup(func() {
		cancel()
		select {
		case <-started:
		default:
			return
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("synthetic collection did not stop")
		}
	})
	svc.EnableIndependentSnapshots(nil)
	svc.Validate = func(context.Context, string) error { return nil }
	svc.now = func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
	handler := svc.Handler()
	refresh := func(want *time.Time, state string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/refresh",
			strings.NewReader(`{"accountIds":["`+account+`"],"wallets":["spot"]}`))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request)
		var items []struct {
			State                   string
			TargetAt, PriceTargetAt *time.Time
		}
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != 1 ||
			items[0].State != state || items[0].TargetAt == nil || !items[0].TargetAt.Equal(target) ||
			!strings.Contains(w.Body.String(), `"priceTargetAt":`) {
			t.Fatalf("refresh HTTP %d: %s", w.Code, w.Body)
		}
		if item := items[0]; (want == nil) != (item.PriceTargetAt == nil) || want != nil && !item.PriceTargetAt.Equal(*want) {
			t.Fatalf("unexpected price round: %s", w.Body)
		}
	}
	refresh(nil, "started")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("synthetic collection did not start")
	}
	clock.Store(priceTarget.Unix())
	refresh(nil, "already_running")
	instrument := "synthetic:refresh-" + account
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state)
		VALUES($1,$2,$1,'running')`, priceTarget, instrument); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost.collection_price_tasks WHERE instrument=$1", instrument); err != nil {
			t.Error(err)
		}
	})
	refresh(&priceTarget, "already_running")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "LOCK TABLE bifrost.collection_price_tasks IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	refresh(nil, "already_running")
	if time.Since(before) > time.Second {
		t.Fatal("optional price-round read blocked wallet refresh")
	}
}
