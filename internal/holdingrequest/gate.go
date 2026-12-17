package holdingrequest

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"bifrost/internal/applog"
)

// BanStore stores only exchange scopes and cooldown timestamps.
type BanStore interface {
	LoadBans(context.Context) (map[string]time.Time, error)
	SaveBan(context.Context, string, time.Time) error
	ClearBan(context.Context, string) error
}

type Gate struct {
	mu     sync.Mutex
	store  BanStore
	scopes map[string]*scopeGate
}

type scopeGate struct {
	mu         sync.Mutex
	ban        *ban
	lastBan    time.Time
	probe      chan struct{}
	persisting chan struct{}
	rates      map[string]time.Time
	circuits   map[endpoint]*circuit
	requests   map[endpoint]*requestRecord
	quotas     map[string]quotaUsage
}

type ban struct {
	until time.Time
}

type blocked struct {
	failure  *Failure
	probe    <-chan struct{} // 探测或同 scope 的封禁持久化完成时关闭。
	terminal bool
}

func NewGate(store BanStore) *Gate {
	return &Gate{store: store, scopes: make(map[string]*scopeGate)}
}

// Restore runs after acquiring the workspace's collector lock and before making exchange requests.
func (g *Gate) Restore(ctx context.Context) error {
	if g.store == nil {
		return nil
	}
	bans, err := g.store.LoadBans(ctx)
	if err != nil {
		return err
	}
	for scope, until := range bans {
		s := g.scope(scope)
		s.mu.Lock()
		s.ban = &ban{until: until}
		s.mu.Unlock()
	}
	return nil
}

func (g *Gate) scope(scope string) *scopeGate {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.scopes[scope]
	if s == nil {
		s = &scopeGate{}
		g.scopes[scope] = s
	}
	return s
}

func (s *scopeGate) check(rateKey string, now, batchStarted time.Time) blocked {
	if !batchStarted.IsZero() && !s.lastBan.IsZero() && !s.lastBan.Before(batchStarted) {
		return blocked{failure: &Failure{Code: ExchangeBanned}, terminal: true}
	}
	if entry := s.ban; entry != nil {
		wait := s.persisting
		if wait == nil {
			wait = s.probe
		}
		if now.Before(entry.until) || wait != nil {
			return blocked{failure: &Failure{Code: ExchangeBanned, RetryAt: entry.until}, probe: wait}
		}
	}
	if until := s.rateUntil(rateKey); now.Before(until) {
		return blocked{failure: &Failure{Code: RateLimited, RetryAt: until}}
	}
	return blocked{}
}

func (s *scopeGate) rateUntil(rateKey string) time.Time {
	if shared := s.rates[""]; shared.After(s.rates[rateKey]) {
		return shared
	}
	return s.rates[rateKey]
}

func (g *Gate) pending(scope, rateKey string) blocked {
	return g.pendingForBatch(scope, rateKey, time.Time{})
}

func (g *Gate) pendingForBatch(scope, rateKey string, batchStarted time.Time) blocked {
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.check(rateKey, time.Now(), batchStarted)
}

func (g *Gate) claim(scope, rateKey string, latest time.Time) (*ban, blocked) {
	return g.claimForBatch(scope, rateKey, latest, time.Time{})
}

func (g *Gate) claimForBatch(scope, rateKey string, latest, batchStarted time.Time) (*ban, blocked) {
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if !latest.IsZero() && !now.Before(latest) {
		return nil, blocked{failure: &Failure{Code: WindowExpired}}
	}
	if wait := s.check(rateKey, now, batchStarted); wait.failure != nil {
		return nil, wait
	}
	if s.ban != nil {
		s.probe = make(chan struct{})
	}
	return s.ban, blocked{}
}

// abandonProbe releases an exchange probe that did not send a request.
func (g *Gate) abandonProbe(scope string, probe *ban) {
	if probe == nil {
		return
	}
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.probe)
	s.probe = nil
}

func (g *Gate) finish(ctx context.Context, scope, rateKey string, probe *ban, failure *Failure) error {
	if persist := g.publishFinish(scope, rateKey, probe, failure); persist != nil {
		return persist(ctx)
	}
	return nil
}

// publishFinish 同步发布冷却及持久化屏障。调用方释放请求槽后须执行返回的回调一次。
func (g *Gate) publishFinish(scope, rateKey string, probe *ban, failure *Failure) func(context.Context) error {
	banned := failure != nil && failure.Code == ExchangeBanned
	limited := failure != nil && failure.Code == RateLimited && (rateKey != "" || failure.SharedRateLimit)
	if limited && failure.SharedRateLimit {
		rateKey = ""
	}
	if probe == nil && !banned && !limited {
		return nil
	}
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if limited {
		for key, until := range s.rates {
			if !now.Before(until) {
				delete(s.rates, key)
			}
		}
		if s.rates[rateKey].Before(failure.RetryAt) {
			if s.rates == nil {
				s.rates = make(map[string]time.Time)
			}
			s.rates[rateKey] = failure.RetryAt
		}
	}

	if probe != nil {
		close(s.probe)
		s.probe = nil
	}
	switch {
	case banned:
		s.lastBan = now
		until := failure.RetryAt
		if s.ban != nil && s.ban.until.After(until) {
			until = s.ban.until
		}
		// 另一条在途请求返回 418 时，旧探测不能解除刚收到的封禁。
		s.ban = &ban{until: until}
		return s.queueBanWrite(g.store, scope, false)
	case probe != nil && s.ban == probe:
		if failure != nil {
			switch failure.Code {
			case Canceled:
				return nil
			case RateLimited, Timeout, ConnectionInterrupted, UpstreamUnavailable, RequestFailed, Panicked:
				until := now.Add(time.Minute)
				if failure.RetryAt.After(until) {
					until = failure.RetryAt
				}
				s.ban = &ban{until: until}
				return s.queueBanWrite(g.store, scope, false)
			}
		}
		return s.queueBanWrite(g.store, scope, true)
	}
	return nil
}

func (s *scopeGate) queueBanWrite(store BanStore, scope string, clear bool) func(context.Context) error {
	if store == nil {
		if clear {
			s.ban = nil
		}
		return nil
	}
	// 同一个 scope 按发布顺序写库，避免尚未完成的解禁删除后续写入的封禁。
	entry := s.ban
	previous := s.persisting
	done := make(chan struct{})
	s.persisting = done
	return func(ctx context.Context) error {
		if previous != nil {
			<-previous
		}
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		err := protect(persist, func(ctx context.Context) error {
			if clear {
				return store.ClearBan(ctx, scope)
			}
			return store.SaveBan(ctx, scope, entry.until)
		})

		s.mu.Lock()
		if clear && s.ban == entry {
			if err == nil {
				s.ban = nil
			} else {
				s.ban = &ban{until: time.Now().Add(time.Minute)}
			}
		}
		if s.persisting == done {
			s.persisting = nil
		}
		close(done)
		s.mu.Unlock()

		if err != nil {
			slog.ErrorContext(persist, "persist exchange ban failed", "scope", scope, "reason", applog.FailureReason(err))
			return &Failure{Code: CooldownUnavailable}
		}
		return nil
	}
}

const BinanceScope = "binance"

func OKXScope(host string) string { return "okx:" + host }

func exchangeScope(host string) string {
	switch host {
	case "api.binance.com", "fapi.binance.com", "data-api.binance.vision":
		return BinanceScope
	case "openapi.okx.com", "www.okx.com", "us.okx.com", "eea.okx.com":
		return OKXScope(host)
	default:
		return ""
	}
}

type managedRequestKey struct{}

type protectedTransport struct {
	next http.RoundTripper
	gate *Gate
}

// Protect shares HTTP 418 bans and Binance IP cooldowns with other read requests
// using the same client. Those callers keep their existing retry policies.
func (g *Gate) Protect(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return protectedTransport{next: base, gate: g}
}

func (t protectedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	scope := exchangeScope(req.URL.Hostname())
	if scope == "" || req.Context().Value(managedRequestKey{}) != nil {
		return t.next.RoundTrip(req)
	}
	rateKey := ""
	if scope == BinanceScope {
		rateKey = BinanceScope
	}
	batchStarted, _ := req.Context().Value(batchKey{}).(time.Time)
	probe, wait := t.gate.claimForBatch(scope, rateKey, time.Time{}, batchStarted)
	if wait.failure != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, wait.failure
	}
	var resp *http.Response
	err := protect(context.WithoutCancel(req.Context()), func(context.Context) (err error) {
		resp, err = t.next.RoundTrip(req)
		return err
	})
	var failure *Failure
	switch {
	case err != nil:
		failure = TransportFailure(err)
	case resp.StatusCode == http.StatusTeapot, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode >= 500,
		resp.StatusCode == http.StatusTooManyRequests && rateKey != "":
		failure = HTTPFailure(resp.StatusCode, resp.Header.Get("Retry-After"), time.Now())
	}
	if finishErr := t.gate.finish(req.Context(), scope, rateKey, probe, failure); finishErr != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, finishErr
	}
	return resp, err
}
