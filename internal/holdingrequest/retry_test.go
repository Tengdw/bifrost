package holdingrequest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestWalletSharesRetryBudgetAcrossPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		var updates []Progress
		ctx, wallet := WithWallet(ctx, NewGate(nil), make(chan struct{}, 1), func(p Progress) {
			updates = append(updates, p)
		})
		for page := 1; page <= 3; page++ {
			start := time.Now()
			requests := 0
			err := Do(ctx, BinanceScope, BinanceScope, nil, func(context.Context) error {
				requests++
				if requests == 2 {
					return nil
				}
				return HTTPFailure(http.StatusRequestTimeout, "", time.Now())
			})
			elapsed := time.Since(start)
			switch page {
			case 1:
				if err != nil || requests != 2 || elapsed < 500*time.Millisecond || elapsed > time.Second {
					t.Fatalf("first retry: requests=%d duration=%v error=%v", requests, elapsed, err)
				}
			case 2:
				if err != nil || requests != 2 || elapsed < time.Second || elapsed > 2*time.Second {
					t.Fatalf("second retry: requests=%d duration=%v error=%v", requests, elapsed, err)
				}
			case 3:
				if Classified(err).Code != Timeout || requests != 1 || elapsed != 0 {
					t.Fatalf("exhausted budget: requests=%d duration=%v error=%v", requests, elapsed, err)
				}
			}
		}
		final := wallet.Finish(&Failure{Code: Timeout})
		if final.RetryCount != 2 || final.RequestPhase != nil || final.NextRetryAt != nil || *final.RetryReason != Timeout {
			t.Fatalf("terminal progress: %+v", final)
		}
		for _, p := range updates {
			if *p.RequestPhase == Waiting && p.NextRetryAt == nil {
				t.Fatal("backoff missing its wake time")
			}
		}
	})
}

func TestCooldownWaitReleasesSlotsAndReservesRequestTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		gate, slots := NewGate(nil), make(chan struct{}, 1)
		start := time.Now()
		var progress Progress
		ctx, wallet := WithWallet(root, gate, slots, func(p Progress) { progress = p })
		done := make(chan error, 1)
		calls := 0
		go func() {
			done <- Do(ctx, BinanceScope, BinanceScope, nil, func(ctx context.Context) error {
				calls++
				switch calls {
				case 1:
					return HTTPFailure(429, "6", time.Now())
				case 2:
					if remaining := 12*time.Second - time.Since(start); remaining < 5*time.Second {
						t.Errorf("retry only had %v left", remaining)
					}
					return HTTPFailure(429, "3", time.Now())
				default:
					t.Error("sent request past reserve deadline")
					return nil
				}
			})
		}()
		synctest.Wait()
		if *progress.RequestPhase != Waiting || progress.NextRetryAt == nil || !progress.NextRetryAt.Equal(start.Add(6*time.Second)) || progress.RetryCount != 0 || len(slots) != 0 {
			t.Fatalf("first wallet did not release its slot during cooldown: %+v", progress)
		}

		sameCtx, same := WithWallet(root, gate, slots, nil)
		sameDone := make(chan error, 1)
		go func() {
			sameDone <- Do(sameCtx, BinanceScope, BinanceScope, nil, func(context.Context) error {
				if time.Since(start) < 6*time.Second {
					t.Error("another Binance wallet ignored the shared cooldown")
				}
				return nil
			})
		}()
		other, _ := WithWallet(root, gate, slots, nil)
		if err := Do(other, OKXScope("openapi.okx.com"), "other-account", nil, func(context.Context) error {
			if time.Now() != start {
				t.Error("unrelated request waited behind Binance cooldown")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		err := <-done
		if Classified(err).Code != RateLimited || calls != 2 || wallet.Finish(err).RetryCount != 1 {
			t.Fatalf("cooldown did not stop early: requests=%d error=%v", calls, err)
		}
		if err := <-sameDone; err == nil && same.Finish(nil).RetryCount != 0 {
			t.Fatal("preexisting cooldown consumed an extra request")
		}
	})
}

func TestNeverRetriesPermissionInvalidDataOrUnclassifiedNetworkError(t *testing.T) {
	for _, failure := range []*Failure{
		HTTPFailure(403, "", time.Now()), DecodeFailure(io.ErrUnexpectedEOF), TransportFailure(errors.New("connection reset")),
	} {
		t.Run(failure.Code, func(t *testing.T) {
			ctx, wallet := WithWallet(t.Context(), NewGate(nil), make(chan struct{}, 1), nil)
			calls := 0
			err := Do(ctx, BinanceScope, BinanceScope, nil, func(context.Context) error {
				calls++
				return failure
			})
			if !errors.Is(err, failure) || wallet.Finish(err).RetryCount != 0 || calls != 1 {
				t.Fatalf("permanent failure retried: requests=%d error=%v", calls, err)
			}
		})
	}
}

func TestRetryAfterSupportsSecondsDateAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header string
		wait   time.Duration
	}{
		{"0", 0}, {" 42 ", 42 * time.Second}, {"129600", 36 * time.Hour},
		{now.Add(40 * time.Second).Format(http.TimeFormat), 40 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0}, {"invalid", time.Minute},
	} {
		if got := RetryAfter(tc.header, now, time.Minute).Sub(now); got != tc.wait {
			t.Errorf("Retry-After %q = %v, want %v", tc.header, got, tc.wait)
		}
	}
}

type memoryBans map[string]time.Time

func (m memoryBans) LoadBans(context.Context) (map[string]time.Time, error) { return m, nil }
func (m memoryBans) SaveBan(_ context.Context, scope string, at time.Time) error {
	m[scope] = at
	return nil
}
func (m memoryBans) ClearBan(_ context.Context, scope string) error {
	delete(m, scope)
	return nil
}

func TestBanSurvivesRestartAndAllowsOnlyOneExpiryProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := make(memoryBans)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		gate := NewGate(store)
		request, _ := WithWallet(ctx, gate, make(chan struct{}, 1), nil)
		err := Do(request, BinanceScope, BinanceScope, nil, func(context.Context) error {
			return HTTPFailure(418, "180", time.Now())
		})
		if Classified(err).Code != ExchangeBanned || !store[BinanceScope].Equal(time.Now().Add(3*time.Minute)) {
			t.Fatalf("ban not recorded: %v %v", err, store)
		}

		gate = NewGate(store)
		if err := gate.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if _, wait := gate.claim(BinanceScope, "", time.Time{}); wait.failure == nil {
			t.Fatal("restart bypassed the ban")
		}
		time.Sleep(3 * time.Minute)
		probe, wait := gate.claim(BinanceScope, "", time.Time{})
		if probe == nil || wait.failure != nil {
			t.Fatal("no probe permitted at expiry")
		}
		if next, wait := gate.claim(BinanceScope, "", time.Time{}); next != nil || wait.probe == nil {
			t.Fatal("another request could probe concurrently")
		}
		if err := gate.finish(ctx, BinanceScope, "", probe, HTTPFailure(418, "6", time.Now())); err != nil {
			t.Fatal(err)
		}
		if _, wait := gate.claim(BinanceScope, "", time.Time{}); wait.failure == nil || !wait.failure.RetryAt.Equal(time.Now().Add(6*time.Second)) {
			t.Fatal("renewed ban not enforced")
		}
		time.Sleep(6 * time.Second)
		probe, wait = gate.claim(BinanceScope, "", time.Time{})
		if probe == nil || wait.failure != nil {
			t.Fatal("renewed ban had no recovery probe")
		}
		if err := gate.finish(ctx, BinanceScope, "", probe, nil); err != nil {
			t.Fatal(err)
		}
		if _, exists := store[BinanceScope]; exists {
			t.Fatal("recovered ban not removed from store")
		}
	})
}

func TestBanTerminatesOnlyAffectedScopeInTheCurrentBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		gate := NewGate(nil)
		slots := make(chan struct{}, 1)
		firstBatch := WithBatch(root, time.Now())
		ctx, wallet := WithWallet(firstBatch, gate, slots, nil)
		ctx = WithOperation(ctx, EarnLocked, 3)
		calls := 0
		err := Do(ctx, BinanceScope, BinanceScope, nil, func(context.Context) error {
			calls++
			return HTTPFailure(http.StatusTeapot, "1", time.Now())
		})
		final := wallet.Finish(wallet.CollectionError(nil))
		if Classified(err).Code != ExchangeBanned || calls != 1 || final.RetryCount != 0 ||
			final.RetryStage == nil || *final.RetryStage != EarnLocked || final.RetryPage == nil || *final.RetryPage != 3 {
			t.Fatalf("ban retried or lost its diagnostics: calls=%d progress=%+v error=%v", calls, final, err)
		}

		time.Sleep(time.Second)
		later, _ := WithWallet(WithBatch(root, time.Now()), gate, slots, nil)
		if err := Do(later, BinanceScope, BinanceScope, nil, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("later batch could not probe after expiry: %v", err)
		}
		same, _ := WithWallet(firstBatch, gate, slots, nil)
		err = Do(same, BinanceScope, BinanceScope, nil, func(context.Context) error {
			t.Error("another wallet in the original batch sent a request after the ban cleared")
			return nil
		})
		if Classified(err).Code != ExchangeBanned {
			t.Fatalf("same-batch request lost the ban reason: %v", err)
		}
		if err := Do(same, OKXScope("openapi.okx.com"), "", nil, func(context.Context) error { return nil }); Classified(err).Code != ExchangeBanned {
			t.Fatalf("wallet collector continued after its terminal ban: %v", err)
		}
		okx, _ := WithWallet(firstBatch, gate, slots, nil)
		if err := Do(okx, OKXScope("openapi.okx.com"), "", nil, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("a different provider was incorrectly terminated: %v", err)
		}
	})
}
