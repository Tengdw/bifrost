package current

import (
	"context"
	"encoding/json"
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
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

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
