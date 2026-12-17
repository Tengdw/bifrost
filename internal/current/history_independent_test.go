package current

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestIndependentHistoryComparesOnlyUsableAccounts(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	date := time.Date(2024, 5, 10, 0, 0, 0, 0, beijing)
	previous := date.AddDate(0, 0, -1)
	open, close := previous.Add(23*time.Hour+45*time.Minute), date.Add(23*time.Hour+45*time.Minute)
	a := historyAccount(t, pool, previous)
	b := historyAccount(t, pool, previous)
	c := historyAccount(t, pool, date)
	historyScope(t, pool, a, previous, "spot")
	historyScope(t, pool, b, previous, "spot")
	historyScope(t, pool, c, date, "spot")
	historyWallet(t, pool, a, open, quantity.Holding{Identity: quantity.Identity{
		Key: "BTC", Asset: "BTC", InstrumentID: a,
	}, Quantity: decimal.NewFromInt(1), Class: "other"})
	historyQuote(t, pool, a, open, "100")
	historyQuote(t, pool, a, close.Add(-30*time.Minute), "110")
	historyQuote(t, pool, a, close.Add(time.Minute), "999")
	historyCash(t, pool, c, close, "50")

	query := "?accountIds=" + a + "&accountIds=" + b + "&accountIds=" + c
	day := historyRequest(t, svc, "/api/v1/calendar/2024-05-10"+query)
	assertHistoryJSON(t, day, `"independentSnapshots":true`, `"pricedSubtotalUsd":"160"`, `"closingUsd":null`,
		`"pnlUsd":"10"`, `"returnRate":"0.1"`, `"netFlowUsd":null`, `"comparableAccountIds":["`+a+`"]`,
		`"accountId":"`+b+`","reason":"equity_unavailable_at_both"`, `"accountId":"`+c+`","reason":"outside_opening_scope"`,
		`"targetAt":"2024-05-10T23:45:00+08:00"`, `"quantityStaleness":"1h_to_24h"`, `"priceStaleness":"under_1h"`)
	next := historyRequest(t, svc, "/api/v1/calendar/2024-05-11"+query)
	var dayValue, nextValue struct {
		Opening json.RawMessage `json:"openingValuation"`
		Closing json.RawMessage `json:"closingValuation"`
	}
	if err := json.Unmarshal(day.Body.Bytes(), &dayValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(next.Body.Bytes(), &nextValue); err != nil {
		t.Fatal(err)
	}
	if len(dayValue.Closing) == 0 || string(dayValue.Closing) != string(nextValue.Opening) {
		t.Fatalf("next opening = %s, prior close = %s", nextValue.Opening, dayValue.Closing)
	}
	assertHistoryJSON(t, next, `"quantityStaleness":"over_24h"`, `"priceStaleness":"1h_to_24h"`)
}

func TestIndependentCalendarUsesConfirmedContractEquityAfterEarnFailure(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	day := time.Date(2024, 5, 10, 0, 0, 0, 0, beijing)
	previous := day.AddDate(0, 0, -1)
	account := historyAccount(t, pool, previous)
	historyScope(t, pool, account, previous, "usdm", "earn")
	store := quantity.NewStore(pool)
	for _, sample := range []struct {
		day    time.Time
		equity int64
		earn   quantity.State
	}{
		{previous, 1000, quantity.Complete},
		{day, 800, quantity.Failed},
	} {
		at := sample.day.Add(23*time.Hour + 45*time.Minute)
		attempt := quantity.Attempt{ID: uuid(), TargetAt: at, FinishedAt: &at, ObservedAt: &at, State: quantity.Complete}
		contract := quantity.Observation{Attempt: attempt, Holdings: []quantity.Holding{{
			Identity: quantity.Identity{Key: "USD", Asset: "USD"},
			Quantity: decimal.NewFromInt(sample.equity), Class: "other",
		}}, Facts: quantity.WalletFacts{Mode: "multi_assets"}}
		if err := store.Record(t.Context(), quantity.Scope{AccountID: account, Provider: "binance", Wallet: "usdm"}, contract); err != nil {
			t.Fatal(err)
		}
		if sample.earn == quantity.Failed {
			attempt.State, attempt.ObservedAt, attempt.Reason = sample.earn, nil, "synthetic earn failure"
		}
		if err := store.Record(t.Context(), quantity.Scope{AccountID: account, Provider: "binance", Wallet: "earn"},
			quantity.Observation{Attempt: attempt}); err != nil {
			t.Fatal(err)
		}
	}
	response := historyRequest(t, svc, "/api/v1/calendar/"+day.Format(dateLayout)+"?accountIds="+account)
	assertHistoryJSON(t, response, `"openingUsd":"1000"`, `"closingUsd":"800"`, `"pnlUsd":"-200"`, `"returnRate":"-0.2"`, `"netFlowUsd":null`)
}

func TestIndependentCalendarPreservesEquityOnPartialWalletTransfers(t *testing.T) {
	for _, wallet := range []struct {
		provider, equity, liquid, unit, mode string
	}{
		{"okx", "trading", "funding", "USDT", "2"},
		{"binance", "usdm", "spot", "", "single_asset"},
	} {
		for _, direction := range [][2]string{{wallet.liquid, wallet.equity}, {wallet.equity, wallet.liquid}} {
			from, to := direction[0], direction[1]
			for _, failedWallet := range direction {
				t.Run(wallet.provider+"/"+from+"_to_"+to+"/"+failedWallet+"_fails", func(t *testing.T) {
					svc, pool := independentHistoryFixture(t)
					day := time.Date(2024, 5, 9, 0, 0, 0, 0, beijing)
					account := historyProviderAccount(t, pool, wallet.provider, day)
					historyProviderScope(t, pool, account, wallet.provider, day, from, to)
					store := quantity.NewStore(pool)
					for round := range 4 {
						date := day.AddDate(0, 0, round)
						at := date.Add(23*time.Hour + 45*time.Minute)
						id := uuid()
						historyAssetQuote(t, pool, account, "USDT", at, "1.02")
						for _, name := range direction {
							observation := quantity.Observation{Attempt: quantity.Attempt{
								ID: id, TargetAt: at, ObservedAt: &at, FinishedAt: &at, State: quantity.Complete,
							}}
							if name == wallet.equity {
								observation.Facts.Mode = wallet.mode
							}
							if (round == 1 || round == 2) && name == failedWallet {
								observation.State, observation.ObservedAt = quantity.Failed, nil
								observation.Reason = "synthetic wallet failure"
							} else if (round == 0 && name == from) || (round != 0 && name == to) {
								observation.Holdings = []quantity.Holding{{
									Identity: quantity.Identity{Key: "USDT", Asset: "USDT", InstrumentID: account, Unit: wallet.unit},
									Quantity: decimal.NewFromInt(100), Class: "other",
								}}
							}
							scope := quantity.Scope{AccountID: account, Provider: wallet.provider, Wallet: name}
							if err := store.Record(t.Context(), scope, observation); err != nil {
								t.Fatal(err)
							}
						}
						if round != 0 {
							response := historyRequest(t, svc, "/api/v1/calendar/"+date.Format(dateLayout)+"?accountIds="+account)
							assertHistoryJSON(t, response, `"openingUsd":"102"`, `"closingUsd":"102"`, `"pnlUsd":"0"`, `"returnRate":"0"`)
						}
					}
				})
			}
		}
	}
}

func TestIndependentHistoryPinsTodayAndComparesPeriodEndpoints(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	today := dayStart(time.Now())
	start := today.AddDate(0, 0, -7)
	a := historyAccount(t, pool, start)
	b := historyAccount(t, pool, start)
	c := historyAccount(t, pool, today)
	zero := historyAccount(t, pool, start)
	historyScope(t, pool, a, start, "spot")
	historyScope(t, pool, b, start, "spot")
	historyScope(t, pool, c, today, "spot")
	historyScope(t, pool, zero, start, "spot")
	historyScope(t, pool, a, today.AddDate(0, 0, -3), "earn")
	historyScope(t, pool, a, today.AddDate(0, 0, -1), "spot")
	target := today
	historyCash(t, pool, a, start, "100")
	historyCash(t, pool, a, target, "110")
	historyCash(t, pool, c, target, "50")
	historyCash(t, pool, zero, start, "0")
	historyCash(t, pool, zero, target, "5")
	historyCash(t, pool, a, target.Add(time.Second), "999")

	query := url.Values{"accountIds": {a, b, c}, "basis": {"latest"},
		"targetAt": {target.Format(time.RFC3339)}, "asOf": {target.Format(time.RFC3339)}}
	dayPath := "/api/v1/calendar/" + today.Format(dateLayout)
	day := historyRequest(t, svc, dayPath+"?"+query.Encode())
	assertHistoryJSON(t, day, `"pricedSubtotalUsd":"160"`, `"pnlUsd":"10"`, `"returnRate":"0.1"`)
	query.Set("days", "7")
	window := historyRequest(t, svc, "/api/v1/performance?"+query.Encode())
	assertHistoryJSON(t, window, `"pnlUsd":"10","netFlowUsd":null,"returnRate":"0.1"`)
	query.Del("days")
	query.Set("month", today.Format("2006-01"))
	month := historyRequest(t, svc, "/api/v1/calendar?"+query.Encode())
	var dayFields struct {
		Closing json.RawMessage `json:"closingValuation"`
	}
	if err := json.Unmarshal(day.Body.Bytes(), &dayFields); err != nil {
		t.Fatal(err)
	}
	for _, response := range []*httptest.ResponseRecorder{window, month} {
		var fields struct {
			Days []struct {
				Date       string          `json:"date"`
				Closing    json.RawMessage `json:"closingValuation"`
				ClosingUSD *string         `json:"closingUsd"`
				PNL        *string         `json:"pnlUsd"`
			} `json:"days"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, value := range fields.Days {
			if value.Date == today.Format(dateLayout) {
				found = true
				if string(value.Closing) != string(dayFields.Closing) || value.PNL == nil || *value.PNL != "10" {
					t.Fatalf("today data differs from date detail: %+v", value)
				}
			}
			if value.Date == today.AddDate(0, 0, -3).Format(dateLayout) && (value.PNL != nil || value.ClosingUSD != nil) {
				t.Fatalf("intermediate gap was filled: %+v", value)
			}
		}
		if !found {
			t.Fatal("today is missing")
		}
	}
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/calendar/"+today.AddDate(0, 0, -3).Format(dateLayout)+"?accountIds="+a),
		`"reason":"wallet_scope_changed"`, `"pnlUsd":null`, `"returnRate":null`)
	query.Del("month")
	query.Set("accountIds", zero)
	assertHistoryJSON(t, historyRequest(t, svc, dayPath+"?"+query.Encode()),
		`"pnlUsd":"5"`, `"returnRate":null`, `"openingUsd":"0"`)
	query.Set("asOf", target.Add(-time.Second).Format(time.RFC3339))
	if rec := historyRequest(t, svc, dayPath+"?"+query.Encode()); rec.Code != 400 {
		t.Fatalf("invalid cutoff status = %d", rec.Code)
	}
}

func TestIndependentHistoryUsesLatestValuationScopeAndTimes(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	today := dayStart(time.Now())
	target, cutoff := today, today.Add(2*time.Second)
	a := historyAccount(t, pool, today.AddDate(0, 0, -1))
	newlyBound := historyAccount(t, pool, target.Add(time.Second))
	observed := target.Add(-time.Hour + time.Second)
	historyScope(t, pool, a, observed, "spot")
	historyCash(t, pool, a, observed, "100")
	query := url.Values{"accountIds": {a, newlyBound}, "basis": {"latest"},
		"targetAt": {target.Format(time.RFC3339)}, "asOf": {cutoff.Format(time.RFC3339)}}
	valuation := historyRequest(t, svc, "/api/v1/valuation?"+query.Encode())
	assertHistoryJSON(t, valuation, `"availableTotalUsd":null`, `"pricedSubtotalUsd":"100"`,
		`"accountId":"`+newlyBound+`"`)
	day := historyRequest(t, svc, "/api/v1/calendar/"+today.Format(dateLayout)+"?"+query.Encode())
	assertHistoryJSON(t, day, `"closingUsd":null`, `"pricedSubtotalUsd":"100"`,
		`"accountId":"`+newlyBound+`","reason":"outside_opening_scope"`)
	var card struct {
		historyAnchor
	}
	var todayValue struct {
		Opening valuationPoint `json:"openingValuation"`
		Closing valuationPoint `json:"closingValuation"`
	}
	if err := json.Unmarshal(valuation.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(day.Body.Bytes(), &todayValue); err != nil {
		t.Fatal(err)
	}
	if !todayValue.Closing.TargetAt.Equal(card.TargetAt) || !todayValue.Closing.AsOf.Equal(card.AsOf) {
		t.Fatalf("closing valuation anchor = %+v, latest valuation anchor = %+v", todayValue.Closing.historyAnchor, card.historyAnchor)
	}
	if todayValue.Opening.QuantityStaleness != "under_1h" || todayValue.Closing.QuantityStaleness != "1h_to_24h" {
		t.Fatalf("opening quantity staleness = %q, latest closing quantity staleness = %q",
			todayValue.Opening.QuantityStaleness, todayValue.Closing.QuantityStaleness)
	}
}

func TestIndependentHistoryReusesEquityAcrossLateCommit(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	today := dayStart(time.Now())
	yesterday := today.AddDate(0, 0, -1)
	account := historyAccount(t, pool, yesterday)
	historyScope(t, pool, account, yesterday, "spot")
	historyCash(t, pool, account, yesterday, "100")

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	scope := quantity.Scope{AccountID: account, Wallet: "spot", Provider: "binance"}
	observation := quantity.Observation{
		Attempt: quantity.Attempt{ID: uuid(), TargetAt: today, ObservedAt: &today, FinishedAt: &today, State: quantity.Complete},
		Holdings: []quantity.Holding{{
			Identity: quantity.Identity{Key: "USD", Asset: "USD", Kind: "cash"},
			Quantity: decimal.NewFromInt(110), Class: "other",
		}},
	}
	if err := quantity.NewStore(pool).RecordTx(t.Context(), tx, scope, observation); err != nil {
		t.Fatal(err)
	}

	query := url.Values{"accountIds": {account}, "basis": {"latest"},
		"targetAt": {today.Format(time.RFC3339)}, "asOf": {today.Format(time.RFC3339)}}
	card := historyRequest(t, svc, "/api/v1/valuation?"+query.Encode())
	assertHistoryJSON(t, card, `"availableTotalUsd":"100"`)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	dayPath := "/api/v1/calendar/" + today.Format(dateLayout)
	assertHistoryJSON(t, historyRequest(t, svc, dayPath+"?"+query.Encode()),
		`"closingUsd":"100"`, `"pnlUsd":"0"`)
	var anchor struct {
		ID string `json:"valuationId"`
	}
	if err := json.Unmarshal(card.Body.Bytes(), &anchor); err != nil {
		t.Fatal(err)
	}
	query.Set("valuationId", anchor.ID)
	for _, path := range []string{
		dayPath + "?",
		"/api/v1/performance?days=7&",
		"/api/v1/calendar?month=" + today.Format("2006-01") + "&",
	} {
		assertHistoryJSON(t, historyRequest(t, svc, path+query.Encode()), `"closingUsd":"100"`, `"pnlUsd":"0"`)
	}

	fresh := historyRequest(t, svc, "/api/v1/valuation?basis=latest&accountIds="+account)
	assertHistoryJSON(t, fresh, `"availableTotalUsd":"110"`)
}

func TestLatestIndependentValuationAnchorsHistoryToServerClock(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	today := time.Date(2026, 11, 30, 0, 0, 0, 0, beijing)
	now := today.Add(23*time.Hour + 59*time.Minute)
	target := now.Truncate(15 * time.Minute)
	svc.now = func() time.Time { return now }

	yesterday := today.AddDate(0, 0, -1)
	account := historyAccount(t, pool, yesterday)
	historyScope(t, pool, account, yesterday, "spot")
	historyCash(t, pool, account, yesterday, "100")
	historyCash(t, pool, account, target, "110")

	query := url.Values{"accountIds": {account}, "basis": {"latest"}}
	card := historyRequest(t, svc, "/api/v1/valuation?"+query.Encode())
	assertHistoryJSON(t, card, `"availableTotalUsd":"110"`)
	var anchor struct {
		historyAnchor
		ID string `json:"valuationId"`
	}
	if err := json.Unmarshal(card.Body.Bytes(), &anchor); err != nil {
		t.Fatal(err)
	}
	if !anchor.TargetAt.Equal(target) || !anchor.AsOf.Equal(now) || anchor.ID == "" {
		t.Fatalf("latest valuation returned %+v, want server slot %s and cutoff %s with valuationId", anchor, target, now)
	}
	query.Set("targetAt", anchor.TargetAt.Format(time.RFC3339Nano))
	query.Set("asOf", anchor.AsOf.Format(time.RFC3339Nano))
	query.Set("valuationId", anchor.ID)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/performance?days=7&"+query.Encode()), `"closingUsd":"110"`, `"pnlUsd":"10"`)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/calendar?month=2026-11&"+query.Encode()), `"closingUsd":"110"`, `"pnlUsd":"10"`)
	dayPath := "/api/v1/calendar/" + today.Format(dateLayout)
	assertHistoryJSON(t, historyRequest(t, svc, dayPath+"?"+query.Encode()), `"closingUsd":"110"`, `"pnlUsd":"10"`)

	// 其他账号范围和已经跨日的锚点都不能改用另一次今日读数。
	query.Del("accountIds")
	rec := historyRequest(t, svc, dayPath+"?"+query.Encode())
	if rec.Code != 409 {
		t.Fatalf("mismatched scope status = %d: %s", rec.Code, rec.Body)
	}
	query.Set("accountIds", account)
	now = now.Add(2 * time.Minute)
	rec = historyRequest(t, svc, dayPath+"?"+query.Encode())
	if rec.Code != 409 {
		t.Fatalf("expired anchor status = %d: %s", rec.Code, rec.Body)
	}
}

func historyScope(t *testing.T, pool *pgxpool.Pool, id string, at time.Time, wallets ...string) {
	t.Helper()
	historyProviderScope(t, pool, id, "binance", at, wallets...)
}

func historyProviderScope(t *testing.T, pool *pgxpool.Pool, id, provider string, at time.Time, wallets ...string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
		VALUES($1,$2,to_jsonb(ARRAY[$3::text]),jsonb_build_object($3::text,jsonb_build_object('provider',$4::text,'scopes',to_jsonb($5::text[]))))`,
		uuid(), at, id, provider, wallets); err != nil {
		t.Fatal(err)
	}
}

func independentHistoryFixture(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	pool, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	svc := NewService(t.Context(), pool, nil)
	svc.IndependentSnapshots = true
	return svc, pool
}

func historyAccount(t *testing.T, pool *pgxpool.Pool, enabled time.Time) string {
	t.Helper()
	return historyProviderAccount(t, pool, "binance", enabled)
}

func historyProviderAccount(t *testing.T, pool *pgxpool.Pool, provider string, enabled time.Time) string {
	t.Helper()
	id := uuid()
	if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		VALUES($1,$2,$3,'synthetic history',$4)`, id, provider, id, enabled); err != nil {
		t.Fatal(err)
	}
	return id
}

func historyCash(t *testing.T, pool *pgxpool.Pool, account string, at time.Time, value string) {
	t.Helper()
	item := quantity.Holding{Identity: quantity.Identity{Key: "USD", Asset: "USD", Kind: "cash"},
		Quantity: decimal.RequireFromString(value), Class: "other"}
	historyWallet(t, pool, account, at, item)
}

func historyQuote(t *testing.T, pool *pgxpool.Pool, instrument string, at time.Time, value string) {
	t.Helper()
	historyAssetQuote(t, pool, instrument, "BTC", at, value)
}

func historyAssetQuote(t *testing.T, pool *pgxpool.Pool, instrument, asset string, at time.Time, value string) {
	t.Helper()
	t.Helper()
	quote := collection.Quote{Price: decimal.RequireFromString(value), Source: "synthetic", Path: asset + "/USD", PricedAt: at, ReceivedAt: at}
	quote = quote.WithUSDBasis("synthetic")
	_, err := priceobservations.NewStore(pool).Write(t.Context(), priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "instrument:" + instrument, Scope: priceobservations.Shared},
		TargetAt: at, AttemptedAt: at, Origin: priceobservations.Live, Quote: &quote,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func historyWallet(t *testing.T, pool *pgxpool.Pool, account string, at time.Time, item quantity.Holding) {
	t.Helper()
	scope := quantity.Scope{AccountID: account, Wallet: "spot", Provider: "binance"}
	observation := quantity.Observation{Attempt: quantity.Attempt{
		ID: uuid(), TargetAt: at, ObservedAt: &at, FinishedAt: &at, State: quantity.Complete,
	}, Holdings: []quantity.Holding{item}}
	if err := quantity.NewStore(pool).Record(t.Context(), scope, observation); err != nil {
		t.Fatal(err)
	}
}

func historyRequest(t *testing.T, svc *Service, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	svc.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestHistoryAndObservationsLogRedactedReadFailures(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	pool.Close()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	now := svc.now()
	for _, path := range []string{
		"/api/v1/performance?days=7",
		"/api/v1/calendar?month=" + now.In(beijing).Format("2006-01"),
		"/api/v1/calendar/" + dayStart(now).AddDate(0, 0, -1).Format(dateLayout),
		"/api/v1/sync/" + uuid() + "/observations",
	} {
		logs.Reset()
		w := historyRequest(t, svc, path)
		if w.Code != 503 || !strings.Contains(w.Body.String(), "read_failed") ||
			strings.Count(logs.String(), `"reason":"pool_closed"`) != 1 {
			t.Errorf("%s HTTP %d %s log=%s", path, w.Code, w.Body, logs.String())
		}
	}
}
