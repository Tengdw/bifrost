package longbridge

import (
	"context"
	"time"

	"bifrost/internal/holdingrequest"
)

type targetBudgetKey struct{}
type shortRetryWindowKey struct{}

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
	budget := &marketBudget{remaining: 1, attempt: attempt}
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

// source keeps time for a preferred minute and limits retries for this source.
// The executor measures the HTTP attempt after admission.
func (b *marketBudget) source(ctx context.Context, path string) (context.Context, context.CancelFunc, time.Duration) {
	deadline, _ := ctx.Deadline()
	available := time.Until(deadline)
	retryWindow := max(b.attempt, available/time.Duration(max(1, b.remaining)))
	b.remaining--
	if ctx.Value(shortRetryWindowKey{}) != nil || path == "/quote/markets/trading-days" || path == "/quote/static-info" {
		retryWindow = b.attempt
	}
	if path == "/quote/history-candlesticks" {
		b.minutePending = false
	}
	if b.minutePending {
		bounded, cancel := context.WithDeadline(ctx, deadline.Add(-b.attempt))
		return bounded, cancel, retryWindow
	}
	bounded, cancel := context.WithCancel(ctx)
	return bounded, cancel, retryWindow
}

func shortMarketRetryWindow(ctx context.Context) context.Context {
	return context.WithValue(ctx, shortRetryWindowKey{}, true)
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
			child := &marketBudget{attempt: budget.attempt, remaining: 2}
			return work(context.WithValue(ctx, targetBudgetKey{}, child))
		}
	}
	return holdingrequest.TryParallel(ctx, source(intraday), source(history))
}
