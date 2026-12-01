package holdingrequest

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestBanPersistenceReleasesRequestSlotAndBlocksOnlyItsScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writing := make(chan struct{})
		resume := make(chan struct{})
		resumeWrite := sync.OnceFunc(func() { close(resume) })
		defer resumeWrite()
		store := gateTestStore{save: func(ctx context.Context, _ string, _ time.Time) error {
			close(writing)
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		start := time.Now()
		gate, slots := NewGate(store), make(chan struct{}, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		batch := WithBatch(ctx, start)
		first, _ := WithWallet(batch, gate, slots, nil)
		firstDone := make(chan error, 1)
		go func() {
			firstDone <- Do(first, BinanceScope, BinanceScope, nil, func(context.Context) error {
				return HTTPFailure(http.StatusTeapot, "0", time.Now())
			})
		}()
		<-writing
		if len(slots) != 0 {
			t.Fatal("ban persistence held a request slot")
		}
		if hold := gate.pending(BinanceScope, BinanceScope); hold.failure == nil || hold.failure.Code != ExchangeBanned || hold.probe == nil {
			t.Fatalf("no ban persistence barrier after immediate expiry: %+v", hold)
		}

		sameBatch, _ := WithWallet(batch, gate, slots, nil)
		if err := Do(sameBatch, BinanceScope, BinanceScope, nil, func(context.Context) error {
			t.Error("same-batch Binance request was sent after the ban")
			return nil
		}); Classified(err).Code != ExchangeBanned || !time.Now().Equal(start) {
			t.Fatalf("same-batch Binance request did not stop immediately: %v", err)
		}
		other, _ := WithWallet(batch, gate, slots, nil)
		if err := Do(other, OKXScope("openapi.okx.com"), "other-account", nil, func(context.Context) error {
			if !time.Now().Equal(start) {
				t.Error("OKX request waited for Binance persistence")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		time.Sleep(time.Nanosecond)
		nextBatch, _ := WithWallet(WithBatch(ctx, time.Now()), gate, slots, nil)
		nextDone := make(chan error, 1)
		go func() {
			nextDone <- Do(nextBatch, BinanceScope, BinanceScope, nil, func(context.Context) error { return nil })
		}()
		synctest.Wait()
		select {
		case err := <-nextDone:
			t.Fatalf("next-batch request returned before persistence completed: %v", err)
		default:
		}
		resumeWrite()
		if err := <-firstDone; Classified(err).Code != ExchangeBanned {
			t.Fatalf("first request lost its ban classification: %v", err)
		}
		if err := <-nextDone; err != nil {
			t.Fatalf("next-batch request could not proceed after persistence: %v", err)
		}
	})
}

func TestRebanPersistsAfterInFlightBanClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		stored := now.Add(-time.Second)
		clearing := make(chan struct{})
		resume := make(chan struct{})
		resumeClear := sync.OnceFunc(func() { close(resume) })
		defer resumeClear()
		writes := 0
		store := gateTestStore{
			loaded: map[string]time.Time{BinanceScope: stored},
			clear: func(ctx context.Context, _ string) error {
				close(clearing)
				select {
				case <-resume:
					stored = time.Time{}
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
			save: func(_ context.Context, _ string, at time.Time) error {
				writes++
				stored = at
				return nil
			},
		}
		ctx := t.Context()
		gate := NewGate(store)
		if err := gate.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		probe, hold := gate.claim(BinanceScope, BinanceScope, time.Time{})
		if probe == nil || hold.failure != nil {
			t.Fatal("expected a recovery probe")
		}
		clearDone := make(chan error, 1)
		go func() { clearDone <- gate.finish(ctx, BinanceScope, BinanceScope, probe, nil) }()
		<-clearing
		if _, hold := gate.claim(BinanceScope, BinanceScope, time.Time{}); hold.failure == nil || hold.probe == nil {
			t.Fatal("request passed the pending clear barrier")
		}

		reban := HTTPFailure(http.StatusTeapot, "90", now)
		persist := gate.publishFinish(BinanceScope, BinanceScope, nil, reban)
		if persist == nil {
			t.Fatal("new ban did not schedule persistence")
		}
		saveDone := make(chan error, 1)
		go func() { saveDone <- persist(ctx) }()
		synctest.Wait()
		if writes != 0 {
			t.Fatal("new ban was saved before the earlier clear finished")
		}
		if hold := gate.pending(BinanceScope, BinanceScope); hold.failure == nil || !hold.failure.RetryAt.Equal(reban.RetryAt) {
			t.Fatalf("new ban did not reach memory before storage: %+v", hold)
		}
		resumeClear()
		if err := <-clearDone; err != nil {
			t.Fatal(err)
		}
		if err := <-saveDone; err != nil {
			t.Fatal(err)
		}
		if writes != 1 || !stored.Equal(reban.RetryAt) {
			t.Fatalf("new ban missing from storage: writes=%d, stored=%v", writes, stored)
		}
		if hold := gate.pending(BinanceScope, BinanceScope); hold.failure == nil || !hold.failure.RetryAt.Equal(stored) {
			t.Fatalf("new ban missing from memory: %+v", hold)
		}
	})
}

func TestProtectSharesBinanceIPCooldownWithHoldings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := NewGate(nil)
		calls := 0
		transport := gate.Protect(gateTestTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": {"10"}},
				Body:       http.NoBody,
			}, nil
		}))
		request := func(host string) (*http.Response, error) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/test", nil)
			if err != nil {
				t.Fatal(err)
			}
			return transport.RoundTrip(req)
		}
		now := time.Now()
		resp, err := request("fapi.binance.com")
		if err != nil || resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("initial 429 was not returned to the caller: response=%v err=%v", resp, err)
		}
		resp.Body.Close()
		if resp, err := request("api.binance.com"); resp != nil || Classified(err).Code != RateLimited || calls != 1 {
			t.Fatalf("another Binance host ignored the IP cooldown: response=%v err=%v calls=%d", resp, err, calls)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
		defer cancel()
		wallet, _ := WithWallet(ctx, gate, make(chan struct{}, 1), nil)
		err = Do(wallet, BinanceScope, BinanceScope, nil, func(context.Context) error {
			t.Error("holdings request ignored the non-holdings cooldown")
			return nil
		})
		if failure := Classified(err); failure.Code != RateLimited || !failure.RetryAt.Equal(now.Add(10*time.Second)) {
			t.Fatalf("holdings did not observe Retry-After: %+v", failure)
		}
		for range 2 {
			resp, err := request("openapi.okx.com")
			if err != nil || resp.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("OKX non-holdings request was blocked: response=%v err=%v", resp, err)
			}
			resp.Body.Close()
		}

		time.Sleep(10 * time.Second)
		ctx, cancel = context.WithTimeout(t.Context(), 7*time.Second)
		defer cancel()
		wallet, _ = WithWallet(ctx, gate, make(chan struct{}, 1), nil)
		sent := false
		err = Do(wallet, BinanceScope, BinanceScope, nil, func(context.Context) error {
			sent = true
			return HTTPFailure(http.StatusTooManyRequests, "9", time.Now())
		})
		if !sent || Classified(err).Code != RateLimited {
			t.Fatalf("expected holdings to publish another 429 after expiry: sent=%v err=%v", sent, err)
		}
		if resp, err := request("data-api.binance.vision"); resp != nil || Classified(err).Code != RateLimited || calls != 3 {
			t.Fatalf("non-holdings request ignored the holdings cooldown: response=%v err=%v calls=%d", resp, err, calls)
		}
	})
}

type gateTestStore struct {
	loaded map[string]time.Time
	save   func(context.Context, string, time.Time) error
	clear  func(context.Context, string) error
}

func (s gateTestStore) LoadBans(context.Context) (map[string]time.Time, error) { return s.loaded, nil }

func (s gateTestStore) SaveBan(ctx context.Context, scope string, at time.Time) error {
	return s.save(ctx, scope, at)
}

func (s gateTestStore) ClearBan(ctx context.Context, scope string) error {
	if s.clear == nil {
		return nil
	}
	return s.clear(ctx, scope)
}

type gateTestTransport func(*http.Request) (*http.Response, error)

func (rt gateTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }
