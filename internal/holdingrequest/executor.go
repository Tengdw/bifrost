package holdingrequest

import (
	"container/list"
	"context"
	"sync"
	"time"
)

type Priority uint8

const (
	Normal Priority = iota
	Recent
	Historical
)

type Timeouts struct {
	Request, Wallet, Price, Round, Backfill time.Duration
}

func DefaultTimeouts() Timeouts {
	return Timeouts{
		Request: defaultRequestTimeout, Wallet: 90 * time.Second, Price: time.Minute,
		Round: 2 * time.Minute, Backfill: 5 * time.Minute,
	}
}

type Executor struct {
	Timeouts Timeouts
	gate     *Gate
	requests *capacity
	database *capacity
}

// NewExecutor shares admission across the workspace. One slot in each resource
// is reserved for normal collection. A single-connection pool is foreground-only.
func NewExecutor(timeouts Timeouts, gate *Gate, requests, database int) *Executor {
	if gate == nil {
		gate = NewGate(nil)
	}
	return &Executor{
		Timeouts: timeouts,
		gate:     gate,
		requests: &capacity{limit: max(requests, 1)},
		database: &capacity{limit: max(database, 1)},
	}
}

// RequestStatuses returns diagnostics from the executor’s shared request gate.
func (e *Executor) RequestStatuses() []RequestStatus {
	return e.gate.RequestStatuses()
}

type requestContext struct {
	executor *Executor
	priority Priority
}
type executorKey struct{}

// Requests establishes the budget for one sequential wallet or quote collector.
func (e *Executor) Requests(ctx context.Context, priority Priority, publish func(Progress)) (context.Context, *Wallet) {
	ctx = context.WithValue(ctx, executorKey{}, requestContext{e, priority})
	return withWallet(ctx, e.gate, e.Timeouts.Request, priority, func(ctx context.Context) (func(), error) {
		return e.requests.acquire(ctx, priority)
	}, publish)
}

// RunForked keeps a parallel reader's retry budget independent and reports its
// actual progress to the collector that started it.
func RunForked(ctx context.Context, work func(context.Context) error) error {
	binding, ok := ctx.Value(executorKey{}).(requestContext)
	if !ok {
		return Run(ctx, work)
	}
	parent := ctx.Value(walletKey{}).(*Wallet)
	key := new(Progress)
	ctx, child := binding.executor.Requests(ctx, binding.priority, func(progress Progress) {
		parent.reportFork(key, progress)
	})
	err := child.CollectionError(Run(ctx, work))
	parent.reportFork(key, child.Finish(err))
	return err
}

// TryParallel runs two independent sources when spare slots are available.
// Each still queues and passes through the same gate, with one retry budget.
func TryParallel(ctx context.Context, first, second func(context.Context) error) (error, error, bool) {
	binding, ok := ctx.Value(executorKey{}).(requestContext)
	if !ok || !binding.executor.requests.canRunPair(binding.priority) {
		return nil, nil, false
	}
	parent := ctx.Value(walletKey{}).(*Wallet)
	var mu sync.Mutex
	var retryProgress Progress
	var sources [2]Progress
	publish := func(source int, progress Progress) {
		mu.Lock()
		defer mu.Unlock()
		if progress.RetryReason != nil {
			retryProgress = progress
		}
		sources[source] = progress
		if parent.publish != nil {
			combined := retryProgress
			combined.RequestPhase, combined.NextRetryAt = nil, nil
			combined.RetryCount = int(parent.retries.Load())
			for _, source := range sources {
				if phasePriority(source.RequestPhase) > phasePriority(combined.RequestPhase) {
					combined.RequestPhase = source.RequestPhase
				}
				if at := source.NextRetryAt; at != nil && (combined.NextRetryAt == nil || at.Before(*combined.NextRetryAt)) {
					combined.NextRetryAt = at
				}
			}
			parent.publish(combined)
		}
	}
	run := func(source int, work func(context.Context) error) (error, error) {
		reader := &Wallet{
			gate: parent.gate, acquire: parent.acquire, requestTimeout: parent.requestTimeout,
			priority: parent.priority, deadline: parent.deadline, started: parent.started,
			retries: parent.retries, publish: func(progress Progress) { publish(source, progress) },
		}
		err := Run(context.WithValue(ctx, walletKey{}, reader), work)
		publish(source, reader.Finish(nil))
		return err, reader.terminal
	}
	type outcome struct{ err, terminal error }
	done := make(chan outcome, 1)
	go func() {
		err, terminal := run(0, first)
		done <- outcome{err, terminal}
	}()
	secondErr, terminal := run(1, second)
	firstResult := <-done
	if firstResult.terminal != nil {
		terminal = firstResult.terminal
	}
	if terminal != nil {
		parent.terminal = terminal
	}
	parent.progress.RetryCount = int(parent.retries.Load())
	if retryProgress.RetryReason != nil {
		parent.progress.RetryReason = retryProgress.RetryReason
		parent.progress.RetryStage, parent.progress.RetryPage = retryProgress.RetryStage, retryProgress.RetryPage
	}
	return firstResult.err, secondErr, true
}

func phasePriority(phase *string) int {
	if phase != nil {
		switch *phase {
		case Requesting:
			return 3
		case Waiting:
			return 2
		case Queued:
			return 1
		}
	}
	return 0
}

// WithRequest bounds a collector which has no managed HTTP adapter.
func (e *Executor) WithRequest(ctx context.Context, priority Priority, work func(context.Context) error) error {
	release, err := e.requests.acquire(ctx, priority)
	if err != nil {
		return err
	}
	defer release()
	return Run(ctx, work)
}

func (e *Executor) WithDatabase(ctx context.Context, priority Priority, work func(context.Context) error) error {
	release, err := e.database.acquire(ctx, priority)
	if err != nil {
		return err
	}
	defer release()
	// pgx operations take ctx directly. A successfully committed transaction
	// must retain its success even if the context expires just after commit.
	return protect(ctx, work)
}

type capacity struct {
	mu               sync.Mutex
	limit, used, low int
	queues           [3]list.List
}

func (c *capacity) canRunPair(priority Priority) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit-c.used >= 2 && (priority == Normal || c.limit-1-c.low >= 2)
}

func (c *capacity) acquire(ctx context.Context, priority Priority) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if priority > Historical || priority != Normal && c.limit == 1 {
		return nil, &Failure{Code: CapacityUnavailable}
	}
	c.mu.Lock()
	ready := make(chan struct{})
	request := c.queues[priority].PushBack(ready)
	c.dispatch()
	c.mu.Unlock()
	release := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.release(priority)
	}
	select {
	case <-ready:
		return release, nil
	case <-ctx.Done():
		c.mu.Lock()
		defer c.mu.Unlock()
		select {
		case <-ready:
			c.release(priority)
		default:
			c.queues[priority].Remove(request)
		}
		return nil, ctx.Err()
	}
}

func (c *capacity) release(priority Priority) {
	c.used--
	if priority != Normal {
		c.low--
	}
	c.dispatch()
}

func (c *capacity) dispatch() {
	for priority := Normal; priority <= Historical; priority++ {
		for queue := &c.queues[priority]; c.used < c.limit && queue.Len() != 0; {
			if priority != Normal {
				if c.low >= c.limit-1 {
					return
				}
				c.low++
			}
			c.used++
			close(queue.Remove(queue.Front()).(chan struct{}))
		}
	}
}
