package precision

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type retryHint time.Duration

func (h retryHint) Error() string             { return "exchange rate limit" }
func (h retryHint) RetryDelay() time.Duration { return time.Duration(h) }

func TestRefreshRetryDelay(t *testing.T) {
	for _, test := range []struct {
		err  error
		want time.Duration
	}{
		{errors.New("exchange unavailable"), 24 * time.Hour},
		{retryHint(time.Hour), 24 * time.Hour},
		{fmt.Errorf("load rules: %w", retryHint(36*time.Hour)), 36 * time.Hour},
	} {
		if got := refreshRetryDelay(test.err); got != test.want {
			t.Errorf("refreshRetryDelay(%v) = %v, want %v", test.err, got, test.want)
		}
	}
}

func TestRunRefreshesMarketsIndependentlyAndPersistsRetry(t *testing.T) {
	store := testStore(t)
	exchange := testExchange(t, store, "spot", "usdm")
	spotStarted, failSpot := make(chan struct{}, 1), make(chan struct{})
	stop := startTestScheduler(t, store, exchange, func(ctx context.Context, market string) (map[string]Rule, error) {
		if market == "spot" {
			select {
			case spotStarted <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			select {
			case <-failSpot:
				return testRules("PARTIAL"), errors.New("synthetic response failure")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return testRules("FUTURES"), nil
	})
	waitTestSignal(t, spotStarted)
	usdm := waitTestSchedule(t, store, exchange, "usdm", func(s marketSchedule) bool { return s.refreshedAt != nil })
	assertTestRules(t, store, exchange, "spot", "OLD")
	assertTestRules(t, store, exchange, "usdm", "FUTURES")
	failedAt := time.Now()
	close(failSpot)
	spot := waitTestSchedule(t, store, exchange, "spot", func(s marketSchedule) bool { return s.retryAt != nil })
	if spot.refreshedAt != nil || spot.retryAt.Before(failedAt.Add(24*time.Hour-time.Microsecond)) ||
		spot.retryAt.After(time.Now().Add(24*time.Hour)) {
		t.Fatalf("after failure, refreshed at %v, retry at %v", spot.refreshedAt, spot.retryAt)
	}
	stop()

	restarted := testStore(t)
	assertTestRules(t, restarted, exchange, "spot", "OLD")
	assertTestRules(t, restarted, exchange, "usdm", "FUTURES")
	calls := make(chan string, 2)
	stop = startTestScheduler(t, restarted, exchange, func(ctx context.Context, market string) (map[string]Rule, error) {
		select {
		case calls <- market:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return testRules("UNEXPECTED"), nil
	})
	select {
	case market := <-calls:
		t.Fatalf("scheduler requested %s before its persisted deadline", market)
	case <-time.After(150 * time.Millisecond):
	}
	stop()

	if _, err := restarted.Pool.Exec(t.Context(), `
		UPDATE bifrost.precision_markets SET retry_at=$3 WHERE exchange=$1 AND market=$2`,
		exchange, "spot", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	startTestScheduler(t, restarted, exchange, func(_ context.Context, market string) (map[string]Rule, error) {
		return testRules("RECOVERED"), nil
	})
	waitTestSchedule(t, restarted, exchange, "spot", func(s marketSchedule) bool {
		return s.refreshedAt != nil && s.retryAt == nil
	})
	assertTestRules(t, restarted, exchange, "spot", "RECOVERED")
	got, err := restarted.marketSchedule(t.Context(), exchange, "usdm")
	if err != nil || got.refreshedAt == nil || !got.refreshedAt.Equal(*usdm.refreshedAt) {
		t.Fatalf("USD-M refresh changed to %+v, error %v", got, err)
	}
}

func TestOverlappingRefreshPreservesNewerSnapshot(t *testing.T) {
	store := testStore(t)
	exchange := testExchange(t, store, "spot")
	previous := time.Now().Add(-25 * time.Hour).Truncate(time.Microsecond)
	if _, err := store.Pool.Exec(t.Context(), `
		UPDATE bifrost.precision_markets SET refreshed_at=$2 WHERE exchange=$1`, exchange, previous); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		finished <- store.refreshMarket(ctx, exchange, "spot", &previous, func(ctx context.Context, _ string) (map[string]Rule, error) {
			close(started)
			select {
			case <-release:
				return testRules("STALE"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}()
	waitTestSignal(t, started)
	if err := store.publish(t.Context(), exchange, "spot", &previous, testRules("NEW")); err != nil {
		t.Fatal(err)
	}
	winner, err := store.marketSchedule(t.Context(), exchange, "spot")
	if err != nil || winner.refreshedAt == nil || winner.refreshedAt.Equal(previous) {
		t.Fatalf("newer snapshot schedule = %+v, error = %v", winner, err)
	}
	close(release)
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertTestRules(t, store, exchange, "spot", "NEW")
	result, err := store.marketSchedule(t.Context(), exchange, "spot")
	if err != nil || result.retryAt != nil || result.refreshedAt == nil || !result.refreshedAt.Equal(*winner.refreshedAt) {
		t.Fatalf("stale publication changed schedule to %+v, error = %v", result, err)
	}
}

func TestRunCancelsInFlightLoad(t *testing.T) {
	store := testStore(t)
	exchange := testExchange(t, store, "spot")
	started := make(chan struct{})
	stop := startTestScheduler(t, store, exchange, func(ctx context.Context, _ string) (map[string]Rule, error) {
		close(started)
		<-ctx.Done()
		return testRules("CANCELED"), nil
	})
	waitTestSignal(t, started)
	stop()
	assertTestRules(t, store, exchange, "spot", "OLD")
	schedule, err := store.marketSchedule(t.Context(), exchange, "spot")
	if err != nil || schedule.refreshedAt != nil || schedule.retryAt != nil {
		t.Fatalf("canceled refresh changed schedule to %+v, error = %v", schedule, err)
	}
}

func startTestScheduler(t *testing.T, store Store, exchange string, load func(context.Context, string) (map[string]Rule, error)) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.Run(ctx, exchange, load)
	}()
	stop := func() {
		cancel()
		waitTestSignal(t, done)
	}
	t.Cleanup(stop)
	return stop
}

func waitTestSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for scheduler")
	}
}

func waitTestSchedule(t *testing.T, store Store, exchange, market string, ready func(marketSchedule) bool) marketSchedule {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		schedule, err := store.marketSchedule(ctx, exchange, market)
		if err != nil {
			t.Fatal(err)
		}
		if ready(schedule) {
			return schedule
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s schedule", market)
	return marketSchedule{}
}

func testRules(base string) map[string]Rule {
	zero := 0
	return map[string]Rule{base + "USD": {Base: base, Quote: "USD", QuantityDigits: &zero}}
}

func assertTestRules(t *testing.T, store Store, exchange, market, base string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	config, err := store.Config(ctx, exchange)
	if err != nil {
		t.Fatal(err)
	}
	rules := config.Markets[market]
	got, ok := rules[base+"USD"]
	if len(rules) != 1 || !ok || got.Base != base || got.Quote != "USD" {
		t.Fatalf("%s rules = %v, want only %sUSD", market, rules, base)
	}
	if base != "OLD" && (got.QuantityDigits == nil || *got.QuantityDigits != 0 || got.PriceDigits != nil) {
		t.Fatalf("%s rules lost zero or null digits: %+v", market, got)
	}
}
