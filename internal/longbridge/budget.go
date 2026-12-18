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

// source bounds admission, attempts and retry waits under the same executor.
func (b *marketBudget) source(ctx context.Context, path string) (context.Context, context.CancelFunc) {
	deadline, _ := ctx.Deadline()
	available := time.Until(deadline)
	attempt := min(b.attempt, available)
	// Sharing time may limit retries, but leaves one full attempt unless
	// a preferred minute needs the time.
	limit := max(attempt, available/time.Duration(max(1, b.remaining)))
	b.remaining--
	switch path {
	case "/quote/markets/trading-days", "/quote/static-info":
		limit = attempt
	case "/quote/history-candlesticks":
		b.minutePending = false
	default:
		if b.minutePending {
			limit = min(limit, max(0, available-b.attempt))
		}
	}
	return context.WithTimeout(ctx, limit)
}

// oneMarketAttempt bounds a prerequisite whose result decides whether a
// later fallback is eligible. The shared executor still controls retries.
func oneMarketAttempt(ctx context.Context) (context.Context, context.CancelFunc) {
	if budget, _ := ctx.Value(targetBudgetKey{}).(*marketBudget); budget != nil {
		return context.WithTimeout(ctx, budget.attempt)
	}
	return context.WithCancel(ctx)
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
