package current

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type backfillTransport func(*http.Request) (*http.Response, error)

func (f backfillTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClosingBackfillRepairsTwoDaysFromConfirmedHoldings(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	start := time.Date(2010, 5, 10, 12, 0, 0, 0, beijing)
	first := dayStart(start).Add(23*time.Hour + 45*time.Minute)
	second := first.AddDate(0, 0, 1)
	now := dayStart(second).AddDate(0, 0, 1)
	svc.now = func() time.Time { return now }
	baseline := first.AddDate(0, 0, -6)
	id := historyAccount(t, pool, baseline)
	historyScope(t, pool, id, baseline, "spot")
	historyWallet(t, pool, id, baseline, quantity.Holding{Identity: quantity.Identity{
		Key: "BTC", Asset: "BTC", InstrumentID: id,
	}, Class: "other", Quantity: decimal.NewFromInt(2)})
	for at := baseline; at.Before(first); at = at.AddDate(0, 0, 1) {
		historyQuote(t, pool, id, at, "80")
	}
	historyQuote(t, pool, id, start, "80")
	historyCash(t, pool, id, now, "999")
	lateAt := first.Add(time.Second)
	late := collection.Quote{Price: decimal.NewFromInt(999), PricedAt: lateAt, ReceivedAt: lateAt, Source: "synthetic late quote", Path: "BTC/USD"}.WithUSDBasis("synthetic")
	priceStore := priceobservations.NewStore(pool)
	key := priceobservations.Key{Instrument: "instrument:" + id, Scope: priceobservations.Shared}
	if _, err := priceStore.Write(t.Context(), priceobservations.Observation{
		Key: key, TargetAt: first, AttemptedAt: lateAt, Origin: priceobservations.Live, Quote: &late,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := priceStore.Write(t.Context(), priceobservations.Observation{
		Key: key, TargetAt: second, AttemptedAt: second, Origin: priceobservations.Live, Reason: priceobservations.MissingQuote,
	}); err != nil {
		t.Fatal(err)
	}

	liveAccount := historyAccount(t, pool, dayStart(second))
	historyScope(t, pool, liveAccount, dayStart(second), "spot")
	historyWallet(t, pool, liveAccount, dayStart(second), quantity.Holding{
		Identity: quantity.Identity{Key: "LIVE09", Asset: "LIVE09", InstrumentID: liveAccount},
		Quantity: decimal.NewFromInt(1), Class: "other",
	})
	historyQuote(t, pool, liveAccount, second, "77")

	var requests atomic.Int32
	client := &http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		q := r.URL.Query()
		end, err := strconv.ParseInt(q.Get("endTime"), 10, 64)
		if err != nil || r.URL.Host != "api.binance.com" || r.URL.Path != "/api/v3/klines" ||
			end != first.UnixMilli()-1 && end != second.UnixMilli()-1 {
			t.Errorf("unexpected history request %s", r.URL)
			return nil, fmt.Errorf("unexpected history request")
		}
		price := "100"
		if end == second.UnixMilli()-1 {
			price = "125"
		}
		if q.Get("symbol") == "USDTUSD" {
			price = "0.98"
		} else if q.Get("symbol") != "BTCUSDT" {
			t.Errorf("unexpected market %q", q.Get("symbol"))
		}
		body := fmt.Sprintf("[[%s,\"1\",\"1\",\"1\",%q,\"1\",%d,\"1\",1,\"1\",\"1\",\"0\"]]", q.Get("startTime"), price, end)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	svc.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(client, nil))

	secondPath := "/api/v1/calendar/2010-05-11?accountIds=" + id
	assertHistoryJSON(t, historyRequest(t, svc, secondPath), `"closingUsd":"1998"`, `"priceStaleness":"1h_to_24h"`)
	for i := 0; i < 2; i++ {
		if err := svc.CheckClosingPrices(t.Context(), now, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("historical requests = %d, want two candle/FX pairs", got)
	}
	assertHistoryJSON(t, historyRequest(t, svc, secondPath),
		`"openingUsd":"196"`, `"closingUsd":"245"`, `"pnlUsd":"49"`, `"returnRate":"0.25"`, `"quantityStaleness":"over_24h"`,
		`"backfilledPriceSources":["Binance.com Spot 15m close × Binance.com Spot 15m close"]`)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/calendar?month=2010-05&accountIds="+id),
		`"closingUsd":"245"`, `"pnlUsd":"49"`)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/performance?days=7&accountIds="+id),
		`"closingUsd":"245"`, `"pnlUsd":"85","netFlowUsd":null,"returnRate":"0.53125"`)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/calendar/2010-05-03?accountIds="+id), `"closingUsd":null`)
	intraday := first.Add(-time.Minute)
	assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/valuation?accountIds="+id+"&targetAt="+intraday.UTC().Format(time.RFC3339)),
		`"availableTotalUsd":"160"`)
	original, err := priceStore.QuoteAtTarget(t.Context(), key, first)
	if err != nil || original == nil || original.Quote.Price.String() != "999" {
		t.Fatalf("original quote = %+v, %v", original, err)
	}
	failure, err := priceStore.LatestFailure(t.Context(), key, second)
	if err != nil || failure == nil || failure.Origin != priceobservations.Live {
		t.Fatalf("original failure = %+v, %v", failure, err)
	}
}

func TestClosingBackfillAtStartupDoesNotBlockRefreshAndResumesAfterCancel(t *testing.T) {
	_, pool := independentHistoryFixture(t)
	start := time.Date(2010, 5, 12, 12, 0, 0, 0, beijing)
	now := dayStart(start).AddDate(0, 0, 2).Add(time.Hour)
	target := closingTarget(dayStart(start))
	id := historyAccount(t, pool, start)
	historyScope(t, pool, id, start, "spot")
	historyWallet(t, pool, id, start, quantity.Holding{
		Identity: quantity.Identity{Key: "BTC", Asset: "BTC", InstrumentID: id},
		Quantity: decimal.NewFromInt(2), Class: "other",
	})
	historyQuote(t, pool, id, start, "80")
	historyCash(t, pool, id, dayStart(start).AddDate(0, 0, 1), "99")

	// The live failure remains independently readable after historical recovery.
	original := priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "instrument:" + id, Scope: priceobservations.Shared},
		TargetAt: target, AttemptedAt: target, Origin: priceobservations.Live, Reason: priceobservations.MissingQuote,
	}
	if _, err := priceobservations.NewStore(pool).Write(t.Context(), original); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	svc := NewService(ctx, pool, func(ctx context.Context, _, _ string, _ *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true}, nil
	})
	svc.now = func() time.Time { return now }
	svc.Validate = func(context.Context, string) error { return nil }
	svc.AllAccounts = func(context.Context) ([]string, error) { return nil, nil }
	svc.SetExecutor(holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 2, int(pool.Config().MaxConns)))

	entered, canceled := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	svc.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(&http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("endTime") != strconv.FormatInt(target.UnixMilli()-1, 10) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
		}
		if requests.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			close(canceled)
		}
		return nil, r.Context().Err()
	})}, nil))
	if err := svc.StartScheduler(ctx, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("startup did not check missed closing prices")
	}
	if err := svc.CheckClosingPrices(ctx, now, true); err != nil || requests.Load() != 1 {
		t.Fatalf("backfill did not coalesce: requests=%d err=%v", requests.Load(), err)
	}
	if status := svc.ClosingPriceBackfillStatus(); status.State != "running" || status.Pending < 1 || !status.TargetAt.Equal(target) {
		t.Fatalf("active diagnostic = %+v", status)
	}
	readClosingDiagnostics(t, svc, original, false)
	tasks, err := svc.Refresh(ctx, []string{id}, []string{"spot"})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("normal refresh = %+v %v", tasks, err)
	}
	for {
		tasks, err = svc.Status(ctx, tasks[0].Batch)
		if err != nil {
			t.Fatal(err)
		}
		if tasks[0].State == "succeeded" {
			break
		}
		if tasks[0].State != "running" || ctx.Err() != nil {
			t.Fatalf("normal refresh could not finish: %+v", tasks)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("backfill did not cancel its HTTP request")
	}
	resumed := NewService(t.Context(), pool, nil)
	resumed.now = func() time.Time { return now }
	resumed.IndependentSnapshots = true
	resumed.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(&http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("endTime") != strconv.FormatInt(target.UnixMilli()-1, 10) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
		}
		price := "1.02"
		if q.Get("symbol") == "BTCUSDT" {
			price = "100"
		}
		body := fmt.Sprintf("[[%s,\"1\",\"1\",\"1\",%q,\"1\",%s,\"1\",1,\"1\",\"1\",\"0\"]]",
			q.Get("startTime"), price, q.Get("endTime"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, nil))
	if err := resumed.CheckClosingPrices(t.Context(), now, true); err != nil {
		t.Fatal(err)
	}
	assertHistoryJSON(t, historyRequest(t, resumed, "/api/v1/calendar/2010-05-12?accountIds="+id), `"closingUsd":"204"`)
	readClosingDiagnostics(t, resumed, original, true)
}

func readClosingDiagnostics(t *testing.T, svc *Service, original priceobservations.Observation, recovered bool) {
	t.Helper()
	response := historyRequest(t, svc, "/api/v1/sync/diagnostics")
	var diagnostics collectionDiagnosis
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &diagnostics) != nil {
		t.Fatalf("closing diagnostics HTTP %d", response.Code)
	}
	status := diagnostics.ClosingBackfill
	if !recovered && (status.State != "running" || status.Pending < 1 || status.DurationMS != nil) {
		t.Fatalf("active closing diagnostics: %+v", status)
	}
	if recovered && (status.Filled < 1 || status.LastSuccessAt == nil || status.DurationMS == nil) {
		t.Fatalf("completed closing diagnostics: %+v", status)
	}
	for _, row := range diagnostics.ClosingFailures {
		if row.Instrument == original.Instrument && row.Origin == "live" && row.TargetAt.Equal(original.TargetAt) {
			if row.Reason != string(original.Reason) || (row.Recovered != nil) != recovered {
				t.Fatalf("closing evidence: %+v", row)
			}
			return
		}
	}
	t.Fatal("original failure missing from closing diagnostics")
}

func TestClosingBackfillPersistsProviderCooldown(t *testing.T) {
	_, pool := independentHistoryFixture(t)
	start := time.Date(2010, 5, 15, 12, 0, 0, 0, beijing)
	now := dayStart(start).AddDate(0, 0, 1)
	id := historyAccount(t, pool, start)
	historyScope(t, pool, id, start, "spot")
	historyWallet(t, pool, id, start, quantity.Holding{
		Identity: quantity.Identity{Key: "BTC", Asset: "BTC", InstrumentID: id},
		Quantity: decimal.NewFromInt(2), Class: "other",
	})
	var calls atomic.Int32
	newService := func() *Service {
		svc := NewService(t.Context(), pool, nil)
		svc.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(&http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"1800"}},
				Body: io.NopCloser(strings.NewReader("synthetic rate limit"))}, nil
		})}, nil))
		return svc
	}
	if err := newService().CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	key := priceobservations.Key{Instrument: "instrument:" + id, Scope: priceobservations.Shared}
	target := closingTarget(dayStart(start))
	retry, err := priceobservations.NewStore(pool).BackfillRetryAt(t.Context(), key, target)
	if err != nil || time.Until(retry) < 25*time.Minute || calls.Load() != 1 {
		t.Fatalf("rate limit persisted as %v, requests=%d, err=%v", retry, calls.Load(), err)
	}
	svc := newService()
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil || calls.Load() != 1 {
		t.Fatalf("restarted worker repeated rate-limited request: count=%d, err=%v", calls.Load(), err)
	}
	if status := svc.ClosingPriceBackfillStatus(); status.State != "pending" || status.Pending < 1 || status.NextRetryAt == nil {
		t.Fatalf("deferred diagnostic = %+v", status)
	}
}

type closingPriceFixture func(context.Context, priceobservations.Request) ([]priceobservations.Observation, error)

func (f closingPriceFixture) ClosingPrices(ctx context.Context, request priceobservations.Request) ([]priceobservations.Observation, error) {
	return f(ctx, request)
}

func TestClosingBackfillKeepsSharedGapAfterOKXOnlyRecovery(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	day := time.Date(1999, 7, 7, 0, 0, 0, 0, beijing)
	target := closingTarget(day)
	seedClosingCoverage(t, pool, day)
	svc.EnableClosingPriceBackfill(closingPriceFixture(func(ctx context.Context, r priceobservations.Request) ([]priceobservations.Observation, error) {
		q := collection.Quote{Price: decimal.NewFromInt(5), Source: "synthetic", PricedAt: target, ReceivedAt: target}
		book := collection.FreezeStablePrices(nil, nil, &q, nil).WithOKXUSDT(map[string]collection.Quote{r.Asset: q})
		r.AsOf = r.TargetAt
		results, err := priceobservations.ResolveLive(ctx, book, nil, r)
		for i := range results {
			results[i].Origin = priceobservations.Backfill
		}
		return results, err
	}))
	if err := svc.CheckClosingPrices(t.Context(), day.AddDate(0, 0, 1), false); err != nil {
		t.Fatal(err)
	}
	status := svc.ClosingPriceBackfillStatus()
	if status.State != "pending" || status.Pending != 1 || status.Filled != 1 || status.NextRetryAt == nil {
		t.Fatalf("closing coverage: %+v", status)
	}
}

func seedClosingCoverage(t *testing.T, pool *pgxpool.Pool, day time.Time) string {
	t.Helper()
	at := day.Add(time.Hour)
	instrument := "crypto:" + strings.ToUpper(strings.ReplaceAll(uuid(), "-", ""))
	t.Cleanup(func() {
		for _, table := range []string{"price_observations", "price_observation_failures"} {
			if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost."+table+" WHERE instrument=$1", instrument); err != nil {
				t.Error(err)
			}
		}
	})
	for provider, wallet := range map[string]string{"binance": "spot", "okx": "trading"} {
		id, batch := uuid(), uuid()
		t.Cleanup(func() {
			for _, table := range []string{"quantity_versions", "quantity_observations"} {
				if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost."+table+" WHERE account_id=$1", id); err != nil {
					t.Error(err)
				}
			}
			if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost.current_batches WHERE id=$1", batch); err != nil {
				t.Error(err)
			}
			if _, err := pool.Exec(context.Background(), "DELETE FROM bifrost.accounts WHERE id=$1", id); err != nil {
				t.Error(err)
			}
		})
		if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,$2,$1::uuid::text,'synthetic closing coverage',$3)`, id, provider, at); err != nil {
			t.Fatal(err)
		}
		scope := quantity.Scope{AccountID: id, Provider: provider, Wallet: wallet}
		if err := quantity.NewStore(pool).Record(t.Context(), scope, quantity.Observation{
			Attempt: quantity.Attempt{ID: uuid(), TargetAt: at, ObservedAt: &at, FinishedAt: &at, State: quantity.Complete},
			Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: instrument[7:], Asset: instrument[7:]},
				Class: "other", Quantity: decimal.NewFromInt(1)}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes)
			VALUES($1,$2,to_jsonb(ARRAY[$3::text]),jsonb_build_object($3::text,jsonb_build_object('provider',$4::text,'scopes',jsonb_build_array($5::text))))`,
			batch, at, id, provider, wallet); err != nil {
			t.Fatal(err)
		}
	}
	return instrument
}

func TestClosingBackfillKeepsOKXCooldownAndRecoveryScoped(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	day := time.Date(1999, 7, 8, 0, 0, 0, 0, beijing)
	target := closingTarget(day)
	instrument := seedClosingCoverage(t, pool, day)
	asset := strings.TrimPrefix(instrument, "crypto:")
	store := priceobservations.NewStore(pool)
	fallbackKey := priceobservations.Key{Instrument: instrument, Scope: priceobservations.OKXFallback}
	if _, err := store.Write(t.Context(), priceobservations.Observation{Key: fallbackKey, TargetAt: target,
		AttemptedAt: target, Origin: priceobservations.Live, Reason: priceobservations.MissingQuote}); err != nil {
		t.Fatal(err)
	}
	var okxCalls int
	var sharedAvailable bool
	source := exchange.NewHistoricalPrices(&http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "openapi.okx.com" {
			okxCalls++
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"1800"}},
				Body: io.NopCloser(strings.NewReader("synthetic rate limit"))}, nil
		}
		body := "[]"
		symbol := r.URL.Query().Get("symbol")
		if symbol == "USDTUSD" || (sharedAvailable && symbol == asset+"USDT") {
			body = fmt.Sprintf("[[%d,\"1\",\"1\",\"1\",\"10\",\"1\",%d,\"1\",1,\"1\",\"1\",\"0\"]]",
				target.Add(-15*time.Minute).UnixMilli(), target.UnixMilli()-1)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, nil)
	svc.EnableClosingPriceBackfill(source)
	now := day.AddDate(0, 0, 1)
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	sharedKey := priceobservations.Key{Instrument: instrument, Scope: priceobservations.Shared}
	sharedRetry, err := store.BackfillRetryAt(t.Context(), sharedKey, target)
	if err != nil || time.Until(sharedRetry) < 4*time.Minute || time.Until(sharedRetry) > 6*time.Minute {
		t.Errorf("shared retry = %v, %v; want ordinary five-minute retry", sharedRetry, err)
	}
	fallbackRetry, err := store.BackfillRetryAt(t.Context(), fallbackKey, target)
	if err != nil || time.Until(fallbackRetry) < 25*time.Minute || okxCalls != 1 {
		t.Errorf("OKX retry = %v, calls = %d, err = %v", fallbackRetry, okxCalls, err)
	}
	for key, want := range map[priceobservations.Key]priceobservations.Reason{
		sharedKey: priceobservations.MissingQuote, fallbackKey: priceobservations.SourceFailed,
	} {
		failure, err := store.LatestFailure(t.Context(), key, target)
		if err != nil || failure == nil || failure.Reason != want {
			t.Errorf("%s failure = %+v, %v; want %s", key.Scope, failure, err, want)
		}
	}
	// Advance the stored shared deadline to simulate its expiry while OKX stays in cooldown.
	if _, err := pool.Exec(t.Context(), `UPDATE bifrost.price_observation_failures SET next_backfill_at=now()-interval '1 second'
		WHERE instrument=$1 AND scope='shared' AND target_at=$2 AND origin='backfill'`, instrument, target); err != nil {
		t.Fatal(err)
	}
	sharedAvailable = true
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	if okxCalls != 1 {
		t.Errorf("shared recovery retried OKX during cooldown: %d calls", okxCalls)
	}
	response := historyRequest(t, svc, "/api/v1/sync/diagnostics")
	var diagnostics collectionDiagnosis
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &diagnostics) != nil {
		t.Fatalf("closing diagnostics HTTP %d", response.Code)
	}
	for _, row := range diagnostics.ClosingFailures {
		if row.Instrument == instrument && row.Scope == "okx_usdt_fallback" && row.Origin == "live" {
			if row.Recovered == nil || row.Reason != string(priceobservations.MissingQuote) {
				t.Errorf("original OKX failure not recovered by shared close: %+v", row)
			}
			return
		}
	}
	t.Fatal("original OKX failure missing")
}

func TestClosingBackfillUsesCachedFXWhileSharedScopeCoolsDown(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	day := time.Date(1999, 7, 9, 0, 0, 0, 0, beijing)
	target := closingTarget(day)
	instrument := seedClosingCoverage(t, pool, day)
	store := priceobservations.NewStore(pool)
	shared := priceobservations.Key{Instrument: instrument, Scope: priceobservations.Shared}
	fallback := priceobservations.Key{Instrument: instrument, Scope: priceobservations.OKXFallback}
	var binanceCalls, okxCalls int
	client := &http.Client{Transport: backfillTransport(func(r *http.Request) (*http.Response, error) {
		status, body := 200, "[]"
		var header http.Header
		switch r.URL.Host {
		case "openapi.okx.com":
			okxCalls++
			if okxCalls == 1 {
				status, header = 429, http.Header{"Retry-After": {"1800"}}
			} else {
				body = fmt.Sprintf(`{"code":"0","msg":"","data":[["%d","5","5","5","5","1","1","1","1"]]}`,
					target.Add(-15*time.Minute).UnixMilli())
			}
		case "api.binance.com":
			binanceCalls++
			if r.URL.Query().Get("symbol") == "USDTUSD" {
				body = fmt.Sprintf(`[[%d,"1","1","1","0.99","1",%d,"1",1,"1","1","0"]]`,
					target.Add(-15*time.Minute).UnixMilli(), target.UnixMilli()-1)
			}
		default:
			t.Fatalf("unexpected historical endpoint: %s", r.URL.Host)
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	source := exchange.NewHistoricalPrices(client, nil)
	svc.EnableClosingPriceBackfill(source)
	now := day.AddDate(0, 0, 1)
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	retry, err := store.BackfillRetryAt(t.Context(), shared, target)
	if err != nil || !retry.After(time.Now()) || okxCalls != 1 {
		t.Fatalf("first scan did not establish independent cooldowns: %v %v, OKX calls %d", retry, err, okxCalls)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE bifrost.price_observation_failures SET next_backfill_at=now()-interval '1 second'
		WHERE instrument=$1 AND scope='okx_usdt_fallback' AND target_at=$2 AND origin='backfill'`, instrument, target); err != nil {
		t.Fatal(err)
	}
	before := binanceCalls
	cold := NewService(t.Context(), pool, nil)
	cold.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(client, nil))
	if err := cold.CheckClosingPrices(t.Context(), now, false); err != nil || binanceCalls != before || okxCalls != 1 {
		t.Fatalf("fallback must wait without cached FX: Binance %d new calls, OKX %d total calls, error %v",
			binanceCalls-before, okxCalls, err)
	}
	// The fixture has advanced the stored OKX deadline. Use a fresh request gate
	// with the same market-data cache to model the expired in-memory deadline.
	svc.SetRequestGate(nil)
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	quote, err := store.QuoteAtTarget(t.Context(), fallback, target)
	if err != nil || quote == nil || quote.Quote.Price.String() != "4.95" {
		t.Fatalf("OKX could not use the cached 0.99 USDT/USD close: %+v %v", quote, err)
	}
	next, err := store.BackfillRetryAt(t.Context(), shared, target)
	if err != nil || !next.Equal(retry) || binanceCalls != before || okxCalls != 2 {
		t.Fatalf("scope cooldown changed: shared retry %v (was %v), Binance %d new calls, OKX %d total calls, error %v",
			next, retry, binanceCalls-before, okxCalls, err)
	}
	if status := svc.ClosingPriceBackfillStatus(); status.Filled != 1 || status.Pending != 1 {
		t.Fatalf("shared holding should remain pending: %+v", status)
	}
}

type equityClosingFixture struct {
	closingPriceFixture
	effective time.Time
}

func (f equityClosingFixture) ExtendedTradesAt(target time.Time) bool {
	return !target.Before(f.effective)
}

func TestEquityClosingBackfillUpdatesAllHistoryViewsAcrossActivation(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	target := time.Date(2010, 5, 9, 23, 45, 0, 0, beijing)
	before := target.AddDate(0, 0, -1)
	now := dayStart(target).AddDate(0, 0, 1)
	svc.now = func() time.Time { return now }

	account := historyAccount(t, pool, before)
	batch := uuid()
	if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.current_batches(id,requested_at,target_at,accounts,expected_scopes)
		VALUES($1,$2,$2,to_jsonb(ARRAY[$3::text]),
		jsonb_build_object($3::text,'{"provider":"binance","scopes":["funding"]}'::jsonb))`, batch, before, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state)
		VALUES($1,$2,'funding','running')`, batch, account); err != nil {
		t.Fatal(err)
	}
	scope := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}
	store := priceobservations.NewStore(pool)
	key := priceobservations.Key{Instrument: "instrument:" + account, Scope: priceobservations.Shared}
	for _, at := range []time.Time{before, target} {
		if err := quantity.NewStore(pool).Record(t.Context(), scope, quantity.Observation{
			Attempt: quantity.Attempt{ID: uuid(), TargetAt: at, ObservedAt: &at, FinishedAt: &at, State: quantity.Complete},
			Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: account},
				Quantity: decimal.NewFromInt(2), Class: "us_equity"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The last legacy close remains eligible to carry but cannot settle the
	// first day's extended-hours valuation before historical evidence is checked.
	oldQuote := collection.Quote{Price: decimal.NewFromInt(100), Source: "longbridge-daily-close", Path: "MU/USD",
		PricedAt: time.Date(2010, 5, 8, 4, 0, 0, 0, beijing), ReceivedAt: before, ValidBefore: target.Add(24 * time.Hour),
		TradingDay: "2010-05-07", VerifiedClose: true}.WithUSDBasis("us_equity")
	if _, err := store.Write(t.Context(), priceobservations.Observation{
		Key: key, TargetAt: before, AttemptedAt: before, Origin: priceobservations.Live, Quote: &oldQuote,
	}); err != nil {
		t.Fatal(err)
	}

	item := holdings.Item{Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", InstrumentID: account,
		Quantity: decimal.NewFromInt(2), Price: &oldQuote.Price}
	if err := svc.saveResult(t.Context(), Task{Batch: batch, Account: account, Wallet: "funding"}, "succeeded", "", collection.Result{
		ObservedAt: before, Complete: true, Items: []holdings.Item{item}, Quotes: map[string]collection.Quote{item.Key: oldQuote},
	}); err != nil {
		t.Fatal(err)
	}

	repaired := collection.Quote{Price: decimal.RequireFromString("103.125"), Source: "longbridge-post-market-1m-close",
		Path: "MU/USD", PricedAt: time.Date(2010, 5, 8, 8, 0, 0, 0, beijing), ReceivedAt: time.Now().UTC(),
		ValidBefore: oldQuote.ValidBefore, TradingDay: "2010-05-07",
		SourceSession: collection.EquityPostMarket, EquityFallback: collection.EquityMarketClosed}.WithUSDBasis("us_equity")
	originalFailure := priceobservations.Observation{Key: key, TargetAt: target, AttemptedAt: target.Add(time.Second),
		Origin: priceobservations.Live, Reason: priceobservations.TimedOut}
	if _, err := store.Write(t.Context(), originalFailure); err != nil {
		t.Fatal(err)
	}
	var checks int
	svc.EnableClosingPriceBackfill(equityClosingFixture{effective: target,
		closingPriceFixture: func(_ context.Context, req priceobservations.Request) ([]priceobservations.Observation, error) {
			if req.Instrument != key.Instrument {
				return nil, nil
			}
			checks++
			if !req.TargetAt.Equal(target) || req.Asset != "MU" || req.Class != "us_equity" {
				t.Fatalf("unexpected historical equity request: %+v", req)
			}
			return []priceobservations.Observation{{Key: key, TargetAt: target, Origin: priceobservations.Backfill, Quote: &repaired}}, nil
		}})
	point := func(at time.Time) string {
		return "/api/v1/valuation?accountIds=" + account + "&targetAt=" + at.UTC().Format(time.RFC3339)
	}
	day := "/api/v1/calendar/2010-05-09?accountIds=" + account
	oldPoint := historyRequest(t, svc, point(before))
	assertHistoryJSON(t, oldPoint, `"priceUsd":"100"`, `"valueUsd":"200"`, `"quoteSource":"longbridge-daily-close"`)
	latestPath := "/api/v1/holdings?batchId=" + batch + "&accountIds=" + account
	oldActual := historyRequest(t, svc, latestPath)
	assertHistoryJSON(t, oldActual, `"priceUsd":"100"`, `"valueUsd":"200"`, `"source":"longbridge-daily-close"`)
	assertHistoryJSON(t, historyRequest(t, svc, day), `"closingUsd":"200"`)
	for i := 0; i < 2; i++ {
		if err := svc.CheckClosingPrices(t.Context(), now, true); err != nil {
			t.Fatal(err)
		}
	}
	if checks != 1 {
		t.Fatalf("eligible new-policy gap should be repaired once, got %d requests", checks)
	}

	failure, err := store.LatestFailure(t.Context(), key, target)
	if err != nil || failure == nil || !failure.AttemptedAt.Equal(originalFailure.AttemptedAt) ||
		failure.Origin != originalFailure.Origin || failure.Reason != originalFailure.Reason {
		t.Fatalf("original price failure changed: %+v, %v", failure, err)
	}
	reopened := NewService(t.Context(), pool, nil)
	reopened.IndependentSnapshots, reopened.now = true, svc.now
	if got := historyRequest(t, reopened, point(before)).Body.String(); got != oldPoint.Body.String() {
		t.Fatalf("pre-activation valuation changed after restart: %s", got)
	}
	if got := historyRequest(t, reopened, latestPath).Body.String(); got != oldActual.Body.String() {
		t.Fatalf("closing recovery changed the original holding: %s", got)
	}
	recovered := historyRequest(t, reopened, point(target))
	assertHistoryJSON(t, recovered,
		`"priceUsd":"103.125"`, `"availableTotalUsd":"206.25"`, `"strictTotalUsd":null`,
		`"state":"backfilled"`, `"sourceSession":"post_market"`,
		`"quoteSource":"longbridge-post-market-1m-close"`)
	var result valuation.Result
	if err := json.Unmarshal(recovered.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Accounts) != 1 || len(result.Accounts[0].Wallets) != 1 ||
		len(result.Accounts[0].Wallets[0].Holdings) != 1 {
		t.Fatalf("expected one holding in recovered valuation: %s", recovered.Body)
	}
	if got := result.Accounts[0].Wallets[0].Holdings[0].PriceSource.MarketAt; got == nil || !got.Equal(repaired.PricedAt) {
		t.Fatalf("marketAt=%v, want %v", got, repaired.PricedAt)
	}
	for _, path := range []string{day, "/api/v1/calendar?month=2010-05&accountIds=" + account,
		"/api/v1/performance?days=7&accountIds=" + account} {
		assertHistoryJSON(t, historyRequest(t, reopened, path),
			`"openingUsd":"200"`, `"closingUsd":"206.25"`, `"pnlUsd":"6.25"`, `"returnRate":"0.03125"`,
			`"backfilledPriceSources":["longbridge-post-market-1m-close"]`)
	}
}

func TestClosingBackfillChecksTargetDespiteEarlierMarketClosedPrice(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	target := time.Date(2010, 5, 8, 23, 45, 0, 0, beijing)
	before := target.Add(-15 * time.Minute)
	now := dayStart(target).AddDate(0, 0, 1)
	svc.now = func() time.Time { return now }
	account := historyAccount(t, pool, before)
	historyScope(t, pool, account, before, "funding")
	scope := quantity.Scope{AccountID: account, Provider: "binance", Wallet: "funding"}
	if err := quantity.NewStore(pool).Record(t.Context(), scope, quantity.Observation{
		Attempt: quantity.Attempt{ID: uuid(), TargetAt: before, ObservedAt: &before, FinishedAt: &before, State: quantity.Complete},
		Holdings: []quantity.Holding{{Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: account},
			Quantity: decimal.NewFromInt(2), Class: "us_equity"}},
	}); err != nil {
		t.Fatal(err)
	}
	key := priceobservations.Key{Instrument: "instrument:" + account, Scope: priceobservations.Shared}
	store := priceobservations.NewStore(pool)
	close := collection.Quote{Price: decimal.NewFromInt(100), Source: "longbridge-daily-close", Path: "MU/USD",
		PricedAt: time.Date(2010, 5, 8, 4, 0, 0, 0, beijing), ReceivedAt: before, ValidBefore: target.Add(24 * time.Hour),
		TradingDay: "2010-05-07", VerifiedClose: true, SourceSession: collection.EquityRegular,
		EquityFallback: collection.EquityMarketClosed}.WithUSDBasis("us_equity")
	if _, err := store.Write(t.Context(), priceobservations.Observation{
		Key: key, TargetAt: before, AttemptedAt: before, Origin: priceobservations.Live, Quote: &close,
	}); err != nil {
		t.Fatal(err)
	}
	repaired := collection.Quote{Price: decimal.NewFromInt(103), Source: "longbridge-post-market-1m-close", Path: "MU/USD",
		PricedAt: time.Date(2010, 5, 8, 7, 58, 0, 0, beijing), ReceivedAt: time.Now().UTC(), ValidBefore: close.ValidBefore,
		TradingDay: close.TradingDay, SourceSession: collection.EquityPostMarket,
		EquityFallback: collection.EquityMarketClosed}.WithUSDBasis("us_equity")
	var checks int
	svc.EnableClosingPriceBackfill(equityClosingFixture{effective: before,
		closingPriceFixture: func(_ context.Context, req priceobservations.Request) ([]priceobservations.Observation, error) {
			if req.Instrument != key.Instrument {
				return nil, nil
			}
			checks++
			if !req.TargetAt.Equal(target) {
				t.Fatalf("historical request target = %v, want %v", req.TargetAt, target)
			}
			return []priceobservations.Observation{{Key: key, TargetAt: target, Origin: priceobservations.Backfill, Quote: &repaired}}, nil
		}})
	dayPath := "/api/v1/calendar/2010-05-08?accountIds=" + account
	assertHistoryJSON(t, historyRequest(t, svc, dayPath), `"closingUsd":"200"`)
	for range 2 {
		if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
			t.Fatal(err)
		}
	}
	if checks != 1 {
		t.Fatalf("expected one request for the closing target, got %d", checks)
	}
	assertHistoryJSON(t, historyRequest(t, svc, dayPath), `"closingUsd":"206"`)
}

func TestClosingBackfillReportsEquityFailureAndRetainsRetry(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	target := time.Date(1997, 7, 12, 23, 45, 0, 0, beijing)
	now := dayStart(target).AddDate(0, 0, 1)
	svc.now = func() time.Time { return now }
	cases := []struct {
		err  error
		want string
	}{
		{&holdingrequest.Failure{Code: holdingrequest.PermissionDenied}, "price_source_permission_denied"},
		{collection.ErrEquitySessionUnverified, "equity_session_unverified"},
		{collection.ErrEquitySessionNoTrades, "equity_session_no_trades"},
		{context.DeadlineExceeded, "price_source_timeout"},
	}
	failureByInstrument := make(map[string]error)
	wantByInstrument := make(map[string]string)
	for _, test := range cases {
		at := target.Add(-time.Hour)
		account := historyAccount(t, pool, at)
		historyScope(t, pool, account, at, "spot")
		historyWallet(t, pool, account, at, quantity.Holding{
			Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: account},
			Class:    "us_equity", Quantity: decimal.NewFromInt(2),
		})
		instrument := "instrument:" + account
		failureByInstrument[instrument] = test.err
		wantByInstrument[instrument] = test.want
	}
	calls := make(map[string]int)
	source := closingPriceFixture(func(_ context.Context, req priceobservations.Request) ([]priceobservations.Observation, error) {
		failure, ok := failureByInstrument[req.Instrument]
		if !ok {
			t.Fatalf("unexpected instrument %s", req.Instrument)
		}
		calls[req.Instrument]++
		return []priceobservations.Observation{{
			Key:      priceobservations.Key{Instrument: req.Instrument, Scope: priceobservations.Shared},
			TargetAt: req.TargetAt, Origin: priceobservations.Backfill, Reason: priceobservations.MissingEquity,
		}}, failure
	})
	svc.EnableClosingPriceBackfill(source)
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	reopened := NewService(t.Context(), pool, nil)
	reopened.IndependentSnapshots, reopened.now = true, svc.now
	reopened.EnableClosingPriceBackfill(source)
	if err := reopened.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	response := historyRequest(t, reopened, "/api/v1/sync/diagnostics")
	var diagnostics collectionDiagnosis
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &diagnostics) != nil {
		t.Fatalf("closing diagnostics: HTTP %d %s", response.Code, response.Body)
	}
	for _, row := range diagnostics.ClosingFailures {
		if want, ok := wantByInstrument[row.Instrument]; ok && row.TargetAt.Equal(target) && row.Origin == "backfill" {
			if row.Reason != want || row.AttemptAt == nil || calls[row.Instrument] != 1 {
				t.Errorf("closing failure %s = %s, want %s; attempts=%d", row.Instrument, row.Reason, want, calls[row.Instrument])
			}
			delete(wantByInstrument, row.Instrument)
		}
	}
	if len(wantByInstrument) != 0 {
		t.Fatalf("missing persisted diagnostics: %v", wantByInstrument)
	}
}

func TestClosingBackfillPersistsProviderDeadlineWithPermissionFailure(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	// Use a separate closing day from the other fixtures sharing this database.
	target := time.Date(1984, 7, 12, 23, 45, 0, 0, beijing)
	now := dayStart(target).AddDate(0, 0, 1)
	svc.now = func() time.Time { return now }
	at := target.Add(-time.Hour)
	account := historyAccount(t, pool, at)
	historyScope(t, pool, account, at, "spot")
	historyWallet(t, pool, account, at, quantity.Holding{
		Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: account},
		Class:    "us_equity", Quantity: decimal.NewFromInt(2),
	})
	retryAt := time.Now().UTC().Truncate(time.Second).Add(10 * time.Minute)
	failure := holdingrequest.MergeSourceFailures(errors.Join(
		&holdingrequest.Failure{Code: holdingrequest.UpstreamUnavailable},
		&holdingrequest.Failure{Code: holdingrequest.RateLimited, RetryAt: retryAt},
		&holdingrequest.Failure{Code: holdingrequest.PermissionDenied},
	))
	calls := 0
	source := closingPriceFixture(func(_ context.Context, request priceobservations.Request) ([]priceobservations.Observation, error) {
		calls++
		return []priceobservations.Observation{{
			Key:      priceobservations.Key{Instrument: request.Instrument, Scope: priceobservations.Shared},
			TargetAt: request.TargetAt, Origin: priceobservations.Backfill, Reason: priceobservations.MissingEquity,
		}}, failure
	})
	svc.EnableClosingPriceBackfill(source)
	if err := svc.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}

	reopened := NewService(t.Context(), pool, nil)
	reopened.IndependentSnapshots, reopened.now = true, svc.now
	reopened.EnableClosingPriceBackfill(source)
	if err := reopened.CheckClosingPrices(t.Context(), now, false); err != nil {
		t.Fatal(err)
	}
	response := historyRequest(t, reopened, "/api/v1/sync/diagnostics")
	var diagnostics collectionDiagnosis
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &diagnostics) != nil {
		t.Fatalf("closing diagnostics: HTTP %d %s", response.Code, response.Body)
	}
	if next := diagnostics.ClosingBackfill.NextRetryAt; next == nil || !next.Equal(retryAt) || calls != 1 {
		t.Fatalf("after reopening: retry at %v, requests %d, want %v and one request", next, calls, retryAt)
	}
	for _, row := range diagnostics.ClosingFailures {
		if row.Instrument == "instrument:"+account && row.TargetAt.Equal(target) && row.Origin == "backfill" {
			if row.Reason != "price_source_permission_denied" {
				t.Errorf("closing failure reason = %q, want permission denied", row.Reason)
			}
			return
		}
	}
	t.Fatal("missing persisted closing failure")
}

func TestCompletedClosingReadsVerifiedLiveQuoteReceivedAfterTarget(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	target := time.Date(2010, 7, 9, 23, 45, 0, 0, beijing)
	prior := target.AddDate(0, 0, -1)
	receipt := target.Add(time.Second)
	now := receipt
	svc.now = func() time.Time { return now }
	account := historyAccount(t, pool, prior)
	historyScope(t, pool, account, prior, "spot")
	item := quantity.Holding{Identity: quantity.Identity{Key: "EQ_MU", Asset: "EQ_MU", InstrumentID: account},
		Class: "us_equity", Quantity: decimal.NewFromInt(2)}
	historyWallet(t, pool, account, prior, item)
	historyWallet(t, pool, account, target, item)
	item.Quantity = decimal.NewFromInt(9)
	historyWallet(t, pool, account, receipt, item)

	store := priceobservations.NewStore(pool)
	key := priceobservations.Key{Instrument: "instrument:" + account, Scope: priceobservations.Shared}
	for _, sample := range []struct {
		target, receipt, selected time.Time
		price                     int64
	}{{prior, prior, time.Time{}, 100}, {target, receipt, target, 103}} {
		quote := collection.Quote{Price: decimal.NewFromInt(sample.price), Source: "longbridge-regular-1m-close", Path: "MU/USD",
			PricedAt: sample.target, ReceivedAt: sample.receipt, SelectedAt: sample.selected, MarketOpen: true,
			ValidBefore: sample.target.Add(3 * time.Hour), TradingDay: sample.target.Format(dateLayout),
			SourceSession: collection.EquityRegular}.WithUSDBasis("us_equity")
		if _, err := store.Write(t.Context(), priceobservations.Observation{
			Key: key, TargetAt: sample.target, AttemptedAt: sample.receipt, Origin: priceobservations.Live, Quote: &quote,
		}); err != nil {
			t.Fatal(err)
		}
	}
	var refetches int
	source := equityClosingFixture{effective: target, closingPriceFixture: func(_ context.Context, req priceobservations.Request) ([]priceobservations.Observation, error) {
		if req.Instrument == key.Instrument {
			refetches++
		}
		return nil, nil
	}}
	svc.EnableClosingPriceBackfill(source)
	point := "/api/v1/valuation?accountIds=" + account + "&targetAt=" + target.UTC().Format(time.RFC3339)
	today := historyRequest(t, svc, point+"&basis=latest&asOf="+target.UTC().Format(time.RFC3339))
	assertHistoryJSON(t, today, `"availableTotalUsd":null`)
	assertHistoryJSON(t, historyRequest(t, svc, point), `"availableTotalUsd":null`)

	now = dayStart(target).AddDate(0, 0, 1)
	reopened := NewService(t.Context(), pool, nil)
	reopened.IndependentSnapshots, reopened.now = true, svc.now
	reopened.EnableClosingPriceBackfill(source)
	for _, path := range []string{"/api/v1/calendar/2010-07-09?", "/api/v1/calendar?month=2010-07&", "/api/v1/performance?days=7&"} {
		assertHistoryJSON(t, historyRequest(t, reopened, path+"accountIds="+account),
			`"openingUsd":"200"`, `"closingUsd":"206"`, `"pnlUsd":"6"`)
	}
	assertHistoryJSON(t, historyRequest(t, reopened, point), `"availableTotalUsd":"206"`, `"origin":"live"`)
	assertHistoryJSON(t, historyRequest(t, reopened, point+"&basis=latest&asOf="+target.UTC().Format(time.RFC3339)),
		`"availableTotalUsd":null`)
	for range 2 {
		if err := reopened.CheckClosingPrices(t.Context(), now, false); err != nil {
			t.Fatal(err)
		}
	}
	if refetches != 0 {
		t.Fatalf("verified live closing quote requested again %d times", refetches)
	}
}

func TestCompletedClosingRetainsObservationCutoffs(t *testing.T) {
	svc, pool := independentHistoryFixture(t)
	target := time.Date(2010, 7, 10, 23, 45, 0, 0, beijing)
	svc.now = func() time.Time { return dayStart(target).AddDate(0, 0, 1) }
	receipt := target.Add(time.Second)
	for _, tt := range []struct {
		name, class                                                string
		roundOffset, selectionOffset, marketOffset, validityOffset time.Duration
		unmarked                                                   bool
	}{
		{name: "old quote without a selection cutoff", class: "us_equity", validityOffset: time.Hour, unmarked: true},
		{name: "different selection cutoff", class: "us_equity", selectionOffset: -time.Second, validityOffset: time.Hour},
		{name: "earlier round", class: "us_equity", roundOffset: -15 * time.Minute, selectionOffset: -15 * time.Minute, validityOffset: time.Hour},
		{name: "market time after close", class: "us_equity", marketOffset: time.Second, validityOffset: time.Hour},
		{name: "expired at target", class: "us_equity", marketOffset: -time.Minute},
		{name: "non-equity holding", class: "other", validityOffset: time.Hour},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := historyAccount(t, pool, target)
			historyScope(t, pool, account, target, "spot")
			historyWallet(t, pool, account, target, quantity.Holding{
				Identity: quantity.Identity{Key: "SYNTH", Asset: "SYNTH", InstrumentID: account},
				Class:    tt.class, Quantity: decimal.NewFromInt(2),
			})
			quote := collection.Quote{Price: decimal.NewFromInt(103), Source: "synthetic", Path: "SYNTH/USD",
				PricedAt: target.Add(tt.marketOffset), ReceivedAt: receipt,
				MarketOpen: true, ValidBefore: target.Add(tt.validityOffset), TradingDay: target.Format(dateLayout),
				SourceSession: collection.EquityRegular}.WithUSDBasis("us_equity")
			if !tt.unmarked {
				quote.SelectedAt = target.Add(tt.selectionOffset)
			}
			if _, err := priceobservations.NewStore(pool).Write(t.Context(), priceobservations.Observation{
				Key:      priceobservations.Key{Instrument: "instrument:" + account, Scope: priceobservations.Shared},
				TargetAt: target.Add(tt.roundOffset), AttemptedAt: receipt, Origin: priceobservations.Live, Quote: &quote,
			}); err != nil {
				t.Fatal(err)
			}
			assertHistoryJSON(t, historyRequest(t, svc, "/api/v1/calendar/2010-07-10?accountIds="+account),
				`"closingUsd":null`)
		})
	}
}
