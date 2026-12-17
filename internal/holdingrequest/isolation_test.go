package holdingrequest_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/holdingrequest"
)

func TestRequestTimeoutRecoversSlotAndRejectsLateSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := holdingrequest.NewGate(nil)
		slots := make(chan struct{}, 1)
		ctx, wallet := holdingrequest.WithWallet(t.Context(), gate, slots, nil)
		err := holdingrequest.Do(ctx, "mock", "", nil, func(context.Context) error {
			panic("synthetic secret")
		})
		if holdingrequest.Classified(err).Code != "panic" || wallet.Finish(err).RetryCount != 0 {
			t.Fatalf("panic diagnosis = %v", err)
		}

		ctx, wallet = holdingrequest.WithWallet(t.Context(), gate, slots, nil)
		err = holdingrequest.Do(ctx, "mock", "", nil, func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Sub(time.Now()) != 10*time.Second {
				t.Fatalf("request deadline = %v (%v)", deadline, ok)
			}
			<-ctx.Done()
			return nil
		})
		if holdingrequest.Classified(err).Code != holdingrequest.Timeout || wallet.Finish(err).RetryCount != 2 {
			t.Fatalf("late result = %v", err)
		}
		sibling, _ := holdingrequest.WithWallet(t.Context(), gate, slots, nil)
		if err := holdingrequest.Do(sibling, "mock", "", nil, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCircuitIsScopedAndRecoveryProbesAreSingle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := holdingrequest.NewGate(nil)
		slots := make(chan struct{}, 4)
		call := func(account, endpoint string, send func(context.Context) error) error {
			ctx, _ := holdingrequest.WithWallet(t.Context(), gate, slots, nil)
			ctx = holdingrequest.WithEndpoint(ctx, endpoint, account)
			return holdingrequest.Do(ctx, "mock", "", nil, send)
		}
		unavailable := func(context.Context) error {
			return &holdingrequest.Failure{Code: holdingrequest.UpstreamUnavailable}
		}
		// 两个钱包共享接口熔断状态，但各自仅能重试两次。
		if err := call("A", "/balances", unavailable); holdingrequest.Classified(err).Code != holdingrequest.UpstreamUnavailable {
			t.Fatal(err)
		}
		if err := call("A", "/balances", unavailable); holdingrequest.Classified(err).Code != "circuit_open" {
			t.Fatalf("fifth failure did not open circuit: %v", err)
		}
		for _, k := range [][2]string{{"B", "/balances"}, {"A", "/other"}, {"", "/balances"}} {
			if err := call(k[0], k[1], func(context.Context) error { return nil }); err != nil {
				t.Fatalf("unrelated scope %v: %v", k, err)
			}
		}
		time.Sleep(5 * time.Minute)
		entered, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- call("A", "/balances", func(ctx context.Context) error {
				close(entered)
				<-release
				return unavailable(ctx)
			})
		}()
		<-entered
		err := call("A", "/balances", func(context.Context) error {
			t.Error("another probe was sent")
			return nil
		})
		if holdingrequest.Classified(err).Code != "circuit_open" {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; holdingrequest.Classified(err).Code != "circuit_open" {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		for range 2 {
			if err := call("A", "/balances", func(context.Context) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestRequestDiagnosticsFollowRateLimitCircuitAndProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := holdingrequest.NewGate(nil)
		slots := make(chan struct{}, 2)
		call := func(send func(context.Context) error) error {
			ctx, _ := holdingrequest.WithWallet(t.Context(), gate, slots, nil)
			ctx = holdingrequest.WithEndpoint(ctx, "/balances", "")
			return holdingrequest.Do(ctx, "mock", "shared", nil, send)
		}
		read := func(want string) holdingrequest.RequestStatus {
			t.Helper()
			rows := gate.RequestStatuses()
			if len(rows) != 1 || rows[0].State != want {
				t.Fatalf("want %s, got %+v", want, rows)
			}
			return rows[0]
		}
		done := make(chan error, 1)
		go func() {
			attempts := 0
			done <- call(func(context.Context) error {
				attempts++
				if attempts == 1 {
					return &holdingrequest.Failure{Code: holdingrequest.RateLimited, RetryAt: time.Now().Add(time.Second)}
				}
				return nil
			})
		}()
		synctest.Wait()
		limited := read("rate_limited")
		if limited.NextRetryAt == nil || limited.LastSuccessAt != nil {
			t.Fatalf("limited = %+v", limited)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		recovered := read("succeeded")
		if recovered.RetryCount != 1 || recovered.LastSuccessAt == nil || recovered.DurationMS == nil || recovered.NextRetryAt != nil {
			t.Fatalf("recovered = %+v", recovered)
		}
		unavailable := func(context.Context) error {
			return &holdingrequest.Failure{Code: holdingrequest.UpstreamUnavailable}
		}
		_ = call(unavailable)
		_ = call(unavailable)
		open := read("circuit_open")
		if open.ConsecutiveFailures != 5 || open.LastSuccessAt == nil || open.NextRetryAt == nil {
			t.Fatalf("open = %+v", open)
		}
		time.Sleep(time.Until(*open.NextRetryAt))
		read("awaiting_probe")
		release := make(chan struct{})
		go func() {
			done <- call(func(context.Context) error { <-release; return nil })
		}()
		synctest.Wait()
		read("probing")
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if restored := read("succeeded"); restored.ConsecutiveFailures != 0 || restored.NextRetryAt != nil {
			t.Fatalf("restored = %+v", restored)
		}
	})
}

func TestExecutorReservesCapacityAndServesPriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), holdingrequest.NewGate(nil), 2, 2)
		for _, use := range []func(context.Context, holdingrequest.Priority, func(context.Context) error) error{
			executor.WithDatabase,
			func(ctx context.Context, priority holdingrequest.Priority, work func(context.Context) error) error {
				ctx, _ = executor.Requests(ctx, priority, nil)
				return holdingrequest.Do(ctx, "mock", "", nil, work)
			},
		} {
			order := make(chan string, 5)
			start := func(priority holdingrequest.Priority, name string, hold <-chan struct{}) {
				t.Helper()
				go func() {
					if err := use(t.Context(), priority, func(context.Context) error {
						order <- name
						if hold != nil {
							<-hold
						}
						return nil
					}); err != nil {
						t.Error(err)
					}
				}()
				synctest.Wait()
			}
			background, normal := make(chan struct{}), make(chan struct{})
			start(holdingrequest.Historical, "active history", background)
			start(holdingrequest.Historical, "queued history", nil)
			start(holdingrequest.Recent, "queued recent", nil)
			start(holdingrequest.Normal, "normal", normal)
			if a, b := <-order, <-order; a != "active history" || b != "normal" {
				t.Fatalf("reserved resource was taken by background: %q, %q", a, b)
			}
			start(holdingrequest.Normal, "queued normal", nil)
			close(background)
			if got := <-order; got != "queued normal" {
				t.Fatalf("expected normal first, got %q", got)
			}
			if got := <-order; got != "queued recent" {
				t.Fatalf("expected recent next, got %q", got)
			}
			if got := <-order; got != "queued history" {
				t.Fatalf("expected history last, got %q", got)
			}
			close(normal)
			synctest.Wait()
		}
	})
}

func TestWeightedQuotaSharesIPAndUIDWithoutSpendingReservedWeight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 2, 2)
		start := time.Now()
		ip := holdingrequest.Quota{Key: "ip", Window: time.Minute, Limit: 10, Reserved: 4, Cost: 6}
		uid := holdingrequest.Quota{Key: "uid:A", Window: time.Minute, Limit: 3, Reserved: 1, Cost: 2}
		call := func(priority holdingrequest.Priority, send func(context.Context) error, quotas ...holdingrequest.Quota) error {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			ctx, _ = executor.Requests(ctx, priority, nil)
			ctx = holdingrequest.WithQuotas(ctx, quotas...)
			return holdingrequest.Do(ctx, "mock", "", nil, send)
		}
		ok := func(context.Context) error { return nil }
		if err := call(holdingrequest.Historical, ok, ip, uid); err != nil {
			t.Fatal(err)
		}
		ip.Cost = 4
		uid.Cost = 1
		if err := call(holdingrequest.Normal, ok, ip, uid); err != nil || time.Now() != start {
			t.Fatalf("normal request lost its reserve: %v", err)
		}
		if err := call(holdingrequest.Normal, func(context.Context) error {
			if time.Since(start) != time.Minute {
				t.Errorf("shared quotas allowed a third request at %v", time.Since(start))
			}
			return nil
		}, ip, uid); err != nil {
			t.Fatal(err)
		}
	})
}
