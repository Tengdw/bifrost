package longbridge

import (
	"context"
	"time"

	"bifrost/internal/holdingrequest"
)

type targetBudgetKey struct{}

type marketBudget struct {
	remaining      int
	attempt, start time.Duration
}

// targetRequestBudget keeps the executor's startup reserve outside of evidence
// acquisition so selection can return and the caller can save the result.
func targetRequestBudget(ctx context.Context) (context.Context, *marketBudget, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(holdingrequest.DefaultTimeouts().Price)
	}
	attempt, start := holdingrequest.RequestWindow(ctx)
	// Alongside the calendar, the longest path can check static info, a
	// snapshot, trades, three minute windows and a daily close.
	budget := &marketBudget{remaining: 8, attempt: attempt, start: start}
	bounded, cancel := context.WithDeadline(ctx, deadline.Add(-start))
	return context.WithValue(bounded, targetBudgetKey{}, budget), budget, cancel
}

// source bounds all attempts, including admission and Retry-After waits. Each
// source still uses the same executor, request priority and shared retry count.
func (b *marketBudget) source(ctx context.Context, path string) (context.Context, context.CancelFunc) {
	deadline, _ := ctx.Deadline()
	available := time.Until(deadline)
	limit := available / time.Duration(max(1, b.remaining))
	b.remaining--
	// Calendar and currency are prerequisites. Give them a full attempt
	// when the remaining evidence requests still have room to start.
	if path == "/quote/markets/trading-days" || path == "/quote/static-info" {
		limit = max(limit, min(b.attempt, available-time.Duration(b.remaining)*b.start))
	}
	return context.WithTimeout(ctx, limit)
}
