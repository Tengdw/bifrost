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
	// 先核验交易日历，取得实际时段后再规划行情来源。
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

// source reserves full attempts for later sources when the budget permits.
// An early failure can retry within its share when not all attempts fit.
func (b *marketBudget) source(ctx context.Context, path string) (context.Context, context.CancelFunc, time.Time) {
	deadline, _ := ctx.Deadline()
	b.remaining--
	now := time.Now()
	later := time.Duration(max(0, b.remaining))
	retryDeadline := deadline.Add(-later * b.attempt)
	if path == "/quote/markets/trading-days" {
		retryDeadline = now.Add(min(deadline.Sub(now), b.attempt))
	} else if left := deadline.Sub(now); left > 0 && left < (later+1)*b.attempt {
		retryDeadline = now.Add(left / (later + 1))
	}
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
