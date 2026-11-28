package precision

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	refreshInterval = 24 * time.Hour
	databaseRetry   = 5 * time.Minute
	databaseTimeout = 15 * time.Second
	loadTimeout     = 30 * time.Second
)

// Run refreshes an exchange's configured markets until ctx is canceled. The caller
// starts it in a goroutine after acquiring the readonly scheduler's singleton lock.
// Load receives the market name and can be called concurrently for different markets.
func (s Store) Run(ctx context.Context, exchange string, load func(context.Context, string) (map[string]Rule, error)) {
	for ctx.Err() == nil {
		queryCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
		markets, err := s.marketNames(queryCtx, exchange)
		cancel()
		if err == nil {
			var workers sync.WaitGroup
			for _, market := range markets {
				workers.Go(func() {
					s.runMarket(ctx, exchange, market, load)
				})
			}
			workers.Wait()
			return
		}
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "Could not read display precision markets", "exchange", exchange, "error", err)
		}
		waitForRefresh(ctx, databaseRetry)
	}
}

func (s Store) runMarket(ctx context.Context, exchange, market string, load func(context.Context, string) (map[string]Rule, error)) {
	for ctx.Err() == nil {
		queryCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
		schedule, err := s.marketSchedule(queryCtx, exchange, market)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "Could not read display precision schedule", "exchange", exchange, "market", market, "error", err)
			}
			waitForRefresh(ctx, databaseRetry)
			continue
		}
		if delay := time.Until(schedule.dueAt()); delay > 0 {
			waitForRefresh(ctx, delay)
			continue
		}
		err = s.refreshMarket(ctx, exchange, market, schedule.refreshedAt, load)
		if err == nil || ctx.Err() != nil {
			continue
		}
		slog.WarnContext(ctx, "Could not refresh display precision", "exchange", exchange, "market", market, "error", err)
		retryAt := time.Now().Add(refreshRetryDelay(err))
		retryCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
		err = s.deferRefresh(retryCtx, exchange, market, schedule.refreshedAt, retryAt)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "Could not save display precision retry", "exchange", exchange, "market", market, "error", err)
			}
			waitForRefresh(ctx, time.Until(retryAt))
		}
	}
}

func (schedule marketSchedule) dueAt() time.Time {
	var due time.Time
	if schedule.refreshedAt != nil {
		due = schedule.refreshedAt.Add(refreshInterval)
	}
	if schedule.retryAt != nil && schedule.retryAt.After(due) {
		return *schedule.retryAt
	}
	return due
}

func refreshRetryDelay(err error) time.Duration {
	var hint interface{ RetryDelay() time.Duration }
	if errors.As(err, &hint) {
		return max(refreshInterval, hint.RetryDelay())
	}
	return refreshInterval
}

func (s Store) refreshMarket(ctx context.Context, exchange, market string, previousRefresh *time.Time, load func(context.Context, string) (map[string]Rule, error)) error {
	loadCtx, cancel := context.WithTimeout(ctx, loadTimeout)
	rules, err := load(loadCtx, market)
	if err == nil {
		err = loadCtx.Err()
	}
	cancel()
	if err != nil {
		return fmt.Errorf("load market rules: %w", err)
	}
	writeCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
	defer cancel()
	if err := s.publish(writeCtx, exchange, market, previousRefresh, rules); err != nil {
		return fmt.Errorf("publish market rules: %w", err)
	}
	return nil
}

func waitForRefresh(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
