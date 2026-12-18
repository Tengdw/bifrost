package longbridge

import (
	"context"
	"time"

	"bifrost/internal/holdingrequest"
)

type targetBudgetKey struct{}

type marketBudget struct {
	remaining     int
	attempt       time.Duration
	minutePending bool
}

// targetRequestBudget keeps the executor's startup reserve outside of evidence
// acquisition so selection can return and the caller can save the result.
func targetRequestBudget(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(holdingrequest.DefaultTimeouts().Price)
	}
	attempt, start := holdingrequest.RequestWindow(ctx)
	// 日历尚未知时，预留币种、快照、逐笔、当前分钟、最多两段此前分钟和日 K。
	budget := &marketBudget{remaining: 8, attempt: attempt}
	bounded, cancel := context.WithDeadline(ctx, deadline.Add(-start))
	return context.WithValue(bounded, targetBudgetKey{}, budget), cancel
}

// planMarketSources budgets the current selection stage. Later fallbacks are
// planned when their prerequisites have been checked.
func planMarketSources(ctx context.Context, sources int, minutePending bool) {
	if budget, _ := ctx.Value(targetBudgetKey{}).(*marketBudget); budget != nil {
		budget.remaining = sources
		budget.minutePending = minutePending
	}
}

// source reserves full attempts for the other planned sources before admitting
// retries. Only the preferred minute can bound an initial source's deadline.
func (b *marketBudget) source(ctx context.Context, path string) (context.Context, context.CancelFunc, time.Time) {
	deadline, _ := ctx.Deadline()
	b.remaining--
	retryDeadline := deadline.Add(-time.Duration(max(0, b.remaining)) * b.attempt)
	if path == "/quote/history-candlesticks" {
		b.minutePending = false
	}
	if b.minutePending {
		sourceDeadline := deadline.Add(-b.attempt)
		bounded, cancel := context.WithDeadline(ctx, sourceDeadline)
		return bounded, cancel, retryDeadline
	}
	bounded, cancel := context.WithCancel(ctx)
	return bounded, cancel, retryDeadline
}

// parallelMinutes uses separate source deadlines within the same target budget.
func parallelMinutes(ctx context.Context, intraday, history func(context.Context) error) (error, error, bool) {
	budget, _ := ctx.Value(targetBudgetKey{}).(*marketBudget)
	deadline, bounded := ctx.Deadline()
	if budget == nil || !bounded || time.Until(deadline) < 2*budget.attempt {
		return nil, nil, false
	}
	source := func(work func(context.Context) error) func(context.Context) error {
		return func(ctx context.Context) error {
			// 两份分钟同时发出，各自给快照和逐笔保留时间。
			child := &marketBudget{attempt: budget.attempt, remaining: budget.remaining - 1}
			return work(context.WithValue(ctx, targetBudgetKey{}, child))
		}
	}
	return holdingrequest.TryParallel(ctx, source(intraday), source(history))
}
