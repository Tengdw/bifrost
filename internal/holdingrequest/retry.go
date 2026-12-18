package holdingrequest

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRetries     = 2
	requestReserve = 5 * time.Second
)

const (
	Queued     = "queued"
	Requesting = "requesting"
	Waiting    = "waiting"
)

type Progress struct {
	RequestPhase *string    `json:"requestPhase"`
	RetryCount   int        `json:"retryCount"`
	RetryReason  *string    `json:"retryReason"`
	RetryStage   *Stage     `json:"retryStage"`
	RetryPage    *int       `json:"retryPage"`
	NextRetryAt  *time.Time `json:"nextRetryAt"`
}

type walletKey struct{}
type batchKey struct{}

func WithBatch(ctx context.Context, started time.Time) context.Context {
	return context.WithValue(ctx, batchKey{}, started)
}

// Wallet belongs to one sequential collector and owns its shared retry budget.
type Wallet struct {
	gate           *Gate
	acquire        func(context.Context) (func(), error)
	requestTimeout time.Duration
	priority       Priority
	deadline       time.Time
	started        time.Time
	progress       Progress
	retries        *atomic.Int32
	operation      operation
	lastFailed     operation
	terminal       error
	publish        func(Progress)
	diagnostic     *requestRun
	forkMu         sync.Mutex
	forks          map[*Progress]Progress
}

func WithWallet(ctx context.Context, gate *Gate, slots chan struct{}, publish func(Progress)) (context.Context, *Wallet) {
	return withWallet(ctx, gate, defaultRequestTimeout, Normal, func(ctx context.Context) (func(), error) {
		select {
		case slots <- struct{}{}:
			return func() { <-slots }, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}, publish)
}

func withWallet(ctx context.Context, gate *Gate, timeout time.Duration, priority Priority, acquire func(context.Context) (func(), error), publish func(Progress)) (context.Context, *Wallet) {
	deadline, _ := ctx.Deadline()
	started, _ := ctx.Value(batchKey{}).(time.Time)
	if started.IsZero() {
		started = time.Now()
	}
	w := &Wallet{gate: gate, acquire: acquire, requestTimeout: timeout, priority: priority, deadline: deadline, started: started, publish: publish, retries: new(atomic.Int32)}
	w.report(Queued, "", time.Time{})
	return context.WithValue(ctx, walletKey{}, w), w
}

func Active(ctx context.Context) bool { return ctx.Value(walletKey{}) != nil }

func (w *Wallet) report(phase, code string, at time.Time) {
	w.progress.RequestPhase = &phase
	w.progress.RetryCount = int(w.retries.Load())
	if code != "" {
		w.recordFailure(code)
	}
	w.progress.NextRetryAt = nil
	if !at.IsZero() {
		w.progress.NextRetryAt = &at
	}
	if w.publish != nil {
		w.publish(w.progress)
	}
}

func (w *Wallet) reportFork(key *Progress, progress Progress) {
	w.forkMu.Lock()
	defer w.forkMu.Unlock()
	if w.forks == nil {
		w.forks = make(map[*Progress]Progress)
	}
	w.forks[key] = progress
	if w.publish != nil {
		w.publish(w.forkProgress(progress.RetryReason))
	}
}

func (w *Wallet) forkProgress(reason *string) Progress {
	progress := Progress{RetryReason: reason}
	for _, fork := range w.forks {
		progress.RetryCount += fork.RetryCount
		if progress.RetryReason == nil {
			progress.RetryReason = fork.RetryReason
		}
		if fork.NextRetryAt != nil && (progress.NextRetryAt == nil || fork.NextRetryAt.Before(*progress.NextRetryAt)) {
			progress.RequestPhase, progress.NextRetryAt = fork.RequestPhase, fork.NextRetryAt
			progress.RetryReason = fork.RetryReason
		} else if fork.RequestPhase != nil && progress.NextRetryAt == nil {
			progress.RequestPhase = fork.RequestPhase
		}
	}
	return progress
}

func (w *Wallet) recordFailure(code string) {
	if code == WindowExpired && w.progress.RetryReason != nil && w.lastFailed == w.operation {
		return
	}
	w.lastFailed = w.operation
	w.progress.RetryReason = &code
	w.progress.RetryStage, w.progress.RetryPage = nil, nil
	if w.operation.stage != "" {
		stage := w.operation.stage
		w.progress.RetryStage = &stage
	}
	if w.operation.page > 0 {
		page := w.operation.page
		w.progress.RetryPage = &page
	}
}

// CollectionError preserves a terminal ban even when the wallet treated its
// last endpoint as optional.
func (w *Wallet) CollectionError(err error) error {
	if w.terminal != nil {
		return w.terminal
	}
	return err
}

func (w *Wallet) Finish(err error) Progress {
	w.forkMu.Lock()
	defer w.forkMu.Unlock()
	if len(w.forks) != 0 {
		var reason *string
		if err != nil {
			code := Classified(err).Code
			reason = &code
		}
		progress := w.forkProgress(reason)
		progress.RequestPhase, progress.NextRetryAt = nil, nil
		return progress
	}
	if err != nil {
		w.recordFailure(Classified(err).Code)
	}
	w.progress.RequestPhase = nil
	w.progress.NextRetryAt = nil
	return w.progress
}

// Do retries only this exchange request; prepare acquires any endpoint pacing
// outside the shared request slots and its release learns if a request was sent.
func Do(ctx context.Context, scope, rateKey string, prepare func(context.Context) (func(bool), error), send func(context.Context) error) error {
	return do(ctx, scope, rateKey, nil, prepare, time.Time{}, 0, send)
}

// DoWithRetryDeadline limits retries to the time left before later sources
// must start. A required source can reserve a short retry window after its
// first retryable HTTP failure. The context deadline still bounds all attempts.
func DoWithRetryDeadline(ctx context.Context, scope, rateKey string, retryDeadline time.Time, firstFailureRetryWindow time.Duration, send func(context.Context) error) error {
	return do(ctx, scope, rateKey, nil, nil, retryDeadline, firstFailureRetryWindow, send)
}

// DoWithCooldown shares endpoint cooldown with other users of the same client.
func DoWithCooldown(ctx context.Context, scope string, cooldown func() time.Time, prepare func(context.Context) (func(bool), error), send func(context.Context) error) error {
	return do(ctx, scope, "", cooldown, prepare, time.Time{}, 0, send)
}

func do(ctx context.Context, scope, rateKey string, cooldown func() time.Time, prepare func(context.Context) (func(bool), error), retryDeadline time.Time, firstFailureRetryWindow time.Duration, send func(context.Context) error) (result error) {
	w, _ := ctx.Value(walletKey{}).(*Wallet)
	if w == nil {
		return send(ctx)
	}
	if w.terminal != nil {
		return w.terminal
	}
	w.operation = operationFromContext(ctx)
	key, _ := ctx.Value(endpointKey{}).(endpoint)
	w.diagnostic = w.gate.beginRequest(scope, rateKey, key, w.progress.RetryCount)
	var retryAt time.Time
	var lastSentError error
	defer func() {
		var admissionReason string
		if result != nil && lastSentError != nil && Classified(result).Code == WindowExpired &&
			Classified(lastSentError).Code == UpstreamUnavailable {
			// The retry never reached the upstream. Keep the actual response
			// for callers and expose the exhausted window in route diagnostics.
			result = lastSentError
			admissionReason = WindowExpired
		}
		if result != nil && !retryAt.IsZero() {
			failure := *Classified(result)
			if retryAt.After(failure.RetryAt) {
				failure.RetryAt = retryAt
				result = errors.Join(&failure, result)
			}
		}
		w.diagnostic.finishWithReason(result, admissionReason)
		w.diagnostic = nil
	}()
	var retryErr error
	latest := w.latestStart(ctx, false)
	for {
		err, sent := w.attempt(ctx, scope, rateKey, key, retryErr, latest, retryDeadline, cooldown, prepare, send)
		if err == nil {
			return nil
		}
		if sent {
			lastSentError = err
		}
		failedAt := time.Now()
		failure := Classified(err)
		if !retryDeadline.IsZero() && failure.RetryAt.After(retryAt) {
			// Retain the provider's deadline if admission later fails.
			retryAt = failure.RetryAt
		}
		w.report(Requesting, failure.Code, time.Time{})
		if failure.Code == ExchangeBanned || failure.Code == CooldownUnavailable {
			w.terminal = err
			return err
		}
		if !sent || ctx.Err() != nil || w.progress.RetryCount >= maxRetries {
			return err
		}
		switch failure.Code {
		case Timeout, UpstreamUnavailable, ConnectionInterrupted, RateLimited:
		default:
			return err
		}
		if retryErr == nil && firstFailureRetryWindow > 0 {
			cutoff := failedAt.Add(firstFailureRetryWindow)
			if deadline, ok := ctx.Deadline(); ok && deadline.Before(cutoff) {
				cutoff = deadline
			}
			if cutoff.After(retryDeadline) {
				retryDeadline = cutoff
			}
		}
		latest = w.latestStart(ctx, true)
		if !retryDeadline.IsZero() {
			// Allow a short retry when a full attempt would consume another source's window.
			limit := retryDeadline.Add(-min(w.requestTimeout/4, time.Second))
			if latest.IsZero() || limit.Before(latest) {
				latest = limit
			}
		}
		switch failure.Code {
		case Timeout, UpstreamUnavailable, ConnectionInterrupted:
			base := (500 * time.Millisecond) << w.progress.RetryCount
			if open := w.gate.pendingCircuit(scope, key); open != nil {
				return open
			}
			at := time.Now().Add(base + rand.N(base+1))
			if failure.RetryAt.After(at) {
				at = failure.RetryAt
			}
			if err := w.wait(ctx, latest, blocked{
				failure: &Failure{Code: failure.Code, RetryAt: at},
			}); err != nil {
				return err
			}
		case RateLimited:
			// After the first failure, the next attempt waits on the shared gate.
		}
		retryErr = err
	}
}

func (w *Wallet) latestStart(ctx context.Context, retry bool) time.Time {
	deadline := w.deadline
	if child, ok := ctx.Deadline(); ok && retry && (deadline.IsZero() || child.Before(deadline)) {
		deadline = child
	}
	if deadline.IsZero() {
		return time.Time{}
	}
	return deadline.Add(-requestStartReserve(w.requestTimeout))
}

func requestStartReserve(timeout time.Duration) time.Duration {
	return min(requestReserve, timeout/2)
}

// RequestWindow returns the HTTP attempt timeout and the executor's latest-start reserve.
func RequestWindow(ctx context.Context) (attempt, reserve time.Duration) {
	attempt = defaultRequestTimeout
	if w, _ := ctx.Value(walletKey{}).(*Wallet); w != nil {
		attempt = w.requestTimeout
	}
	return attempt, requestStartReserve(attempt)
}

func withLatestStart(ctx context.Context, latest time.Time) (context.Context, context.CancelFunc) {
	if latest.IsZero() {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, latest)
}

func endpointHold(cooldown func() time.Time) blocked {
	if cooldown != nil {
		if at := cooldown(); at.After(time.Now()) {
			return blocked{failure: &Failure{Code: RateLimited, RetryAt: at}}
		}
	}
	return blocked{}
}

func (w *Wallet) attempt(ctx context.Context, scope, rateKey string, key endpoint, retryErr error, latest, retryDeadline time.Time, cooldown func() time.Time, prepare func(context.Context) (func(bool), error), send func(context.Context) error) (error, bool) {
	waitCtx, cancel := withLatestStart(ctx, latest)
	defer cancel()
	// A source's deadline can be earlier than the wallet's latest start.
	// Decline waits that already exceed that deadline.
	latest, _ = waitCtx.Deadline()
	rules, _ := ctx.Value(quotasKey{}).([]Quota)
	for {
		wait := w.gate.pendingForBatch(scope, rateKey, w.started)
		if wait.failure == nil {
			wait = endpointHold(cooldown)
		}
		if wait.failure == nil {
			wait = w.gate.retryAfter(scope, key)
		}
		if wait.failure == nil {
			wait.failure = w.gate.quotas(scope, rules, w.priority, false)
		}
		if wait.failure != nil {
			if err := w.wait(waitCtx, latest, wait); err != nil {
				return err, false
			}
			continue
		}
		if open := w.gate.pendingCircuit(scope, key); open != nil {
			return open, false
		}
		w.report(Queued, "", time.Time{})
		var release func(bool)
		if prepare != nil {
			var err error
			release, err = prepare(waitCtx)
			if err != nil {
				if wait := endpointHold(cooldown); wait.failure != nil {
					if err := w.wait(waitCtx, latest, wait); err != nil {
						return err, false
					}
					continue
				}
				if waitCtx.Err() != nil {
					return &Failure{Code: WindowExpired}, false
				}
				return err, false
			}
		}
		free, err := w.acquire(waitCtx)
		if err != nil {
			if release != nil {
				release(false)
			}
			if waitCtx.Err() == nil {
				return err, false
			}
			return &Failure{Code: WindowExpired}, false
		}
		if waitCtx.Err() != nil || !latest.IsZero() && !time.Now().Before(latest) {
			free()
			if release != nil {
				release(false)
			}
			return &Failure{Code: WindowExpired}, false
		}
		var probe *ban
		wait = endpointHold(cooldown)
		if wait.failure == nil {
			wait = w.gate.retryAfter(scope, key)
		}
		if wait.failure == nil {
			probe, wait = w.gate.claimForBatch(scope, rateKey, latest, w.started)
		}
		if wait.failure != nil {
			free()
			if release != nil {
				release(false)
			}
			if wait.failure.Code == WindowExpired {
				return wait.failure, false
			}
			if err := w.wait(waitCtx, latest, wait); err != nil {
				return err, false
			}
			continue
		}
		circuit, open := w.gate.claimCircuit(scope, key)
		if open != nil {
			w.gate.abandonProbe(scope, probe)
			free()
			if release != nil {
				release(false)
			}
			return open, false
		}
		if limit := w.gate.quotas(scope, rules, w.priority, true); limit != nil {
			w.gate.finishCircuit(scope, circuit, context.Canceled)
			w.gate.abandonProbe(scope, probe)
			free()
			if release != nil {
				release(false)
			}
			if err := w.wait(waitCtx, latest, blocked{failure: limit}); err != nil {
				return err, false
			}
			continue
		}
		if retryErr != nil && !w.takeRetry() {
			w.gate.finishCircuit(scope, circuit, context.Canceled)
			w.gate.abandonProbe(scope, probe)
			free()
			if release != nil {
				release(false)
			}
			return retryErr, false
		}
		w.progress.RetryCount = int(w.retries.Load())
		deadline := time.Now().Add(w.requestTimeout)
		if retryErr != nil && !retryDeadline.IsZero() && retryDeadline.Before(deadline) {
			deadline = retryDeadline
		}
		request, cancelRequest := context.WithDeadline(context.WithValue(ctx, managedRequestKey{}, true), deadline)
		started := time.Now().UTC()
		w.diagnostic.send(w.progress.RetryCount, started)
		err = Run(request, func(request context.Context) error {
			w.report(Requesting, "", time.Time{})
			return Run(request, send)
		})
		cancelRequest()
		w.diagnostic.finishSend(started, err)
		w.gate.finishCircuit(scope, circuit, err)
		var failure *Failure
		if err != nil {
			failure = Classified(err)
		}
		persist := w.gate.publishFinish(scope, rateKey, probe, failure)
		free()
		if release != nil {
			release(true)
		}
		if persist != nil {
			if err := persist(ctx); err != nil {
				return err, true
			}
		}
		return err, true
	}
}

func (w *Wallet) takeRetry() bool {
	for used := w.retries.Load(); used < maxRetries; used = w.retries.Load() {
		if w.retries.CompareAndSwap(used, used+1) {
			return true
		}
	}
	return false
}

func (w *Wallet) wait(ctx context.Context, latest time.Time, hold blocked) error {
	if hold.terminal || hold.failure.Code == CapacityUnavailable {
		return hold.failure
	}
	at := hold.failure.RetryAt
	if !latest.IsZero() && !at.Before(latest) || ctx.Err() != nil {
		if hold.failure.Code == RateLimited || hold.failure.Code == ExchangeBanned {
			return hold.failure
		}
		return &Failure{Code: WindowExpired}
	}
	waitCtx, cancel := withLatestStart(ctx, latest)
	defer cancel()
	var timer <-chan time.Time
	if at.After(time.Now()) {
		t := time.NewTimer(time.Until(at))
		defer t.Stop()
		timer = t.C
	} else {
		at = time.Time{}
	}
	if timer == nil && hold.probe == nil {
		return nil
	}
	w.diagnostic.wait(hold.failure.Code, at)
	w.report(Waiting, hold.failure.Code, at)
	select {
	case <-timer:
		return nil
	case <-hold.probe:
		return nil
	case <-waitCtx.Done():
		if hold.failure.Code == RateLimited || hold.failure.Code == ExchangeBanned {
			return hold.failure
		}
		return &Failure{Code: WindowExpired}
	}
}
