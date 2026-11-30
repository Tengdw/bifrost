package okx

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"bifrost/internal/collection"
)

const (
	assetValuationPath = "/api/v5/asset/asset-valuation"
	valuationWindow    = 2 * time.Minute
	valuationRateLimit = time.Second
)

type accountValuation struct {
	TotalBal, Ts string
	Details      map[string]string
}

type valuationRequest struct {
	done      chan struct{}
	expiresAt time.Time
	response  accountValuation
	err       error
}

type valuationKey struct {
	account string
	batchAt time.Time
}

// ValuationCache freezes the first valuation outcome for each account in a batch.
type ValuationCache struct {
	mu       sync.Mutex
	requests map[valuationKey]*valuationRequest
	nextCall map[string]time.Time
}

func (c Collector) accountValuation(ctx context.Context) (accountValuation, error) {
	if c.Valuations == nil || c.AccountID == "" || c.BatchAt.IsZero() {
		return c.loadAccountValuation(ctx)
	}
	cache := c.Valuations
	key := valuationKey{account: c.AccountID, batchAt: c.BatchAt.UTC()}
	cache.mu.Lock()
	now := time.Now()
	for oldKey, request := range cache.requests {
		if !request.expiresAt.IsZero() && !now.Before(request.expiresAt) {
			delete(cache.requests, oldKey)
		}
	}
	for account, next := range cache.nextCall {
		if !now.Before(next) {
			delete(cache.nextCall, account)
		}
	}
	if request := cache.requests[key]; request != nil {
		cache.mu.Unlock()
		select {
		case <-ctx.Done():
			return accountValuation{}, ctx.Err()
		case <-request.done:
			return request.response, request.err
		}
	}
	if cache.requests == nil {
		cache.requests = make(map[valuationKey]*valuationRequest)
	}
	request := &valuationRequest{done: make(chan struct{})}
	cache.requests[key] = request
	cache.mu.Unlock()

	if request.err = cache.waitForRequestSlot(ctx, c.AccountID); request.err == nil {
		request.response, request.err = c.loadAccountValuation(ctx)
	}
	cache.mu.Lock()
	request.expiresAt = time.Now().Add(valuationWindow)
	if deadline, ok := ctx.Deadline(); ok && deadline.After(request.expiresAt) {
		request.expiresAt = deadline
	}
	close(request.done)
	cache.mu.Unlock()
	return request.response, request.err
}

func (cache *ValuationCache) waitForRequestSlot(ctx context.Context, account string) error {
	// 相邻批次分别请求估值，同时遵守同一 OKX 账户的请求间隔。
	for ctx.Err() == nil {
		cache.mu.Lock()
		now := time.Now()
		wait := cache.nextCall[account].Sub(now)
		if wait <= 0 {
			if cache.nextCall == nil {
				cache.nextCall = make(map[string]time.Time)
			}
			cache.nextCall[account] = now.Add(valuationRateLimit)
			cache.mu.Unlock()
			return nil
		}
		cache.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (c Collector) loadAccountValuation(ctx context.Context) (accountValuation, error) {
	var data []accountValuation
	if err := c.Client.Get(ctx, c.Credentials, assetValuationPath, url.Values{"ccy": {"USD"}}, &data); err != nil {
		return accountValuation{}, err
	}
	if len(data) != 1 || data[0].Details == nil {
		return accountValuation{}, errors.New("missing OKX account valuation")
	}
	return data[0], nil
}

func accountEvidence(r *collection.Result) map[string]string {
	// 沿用已有快照的账户级证据键，参考金额单独保存。
	const key = "okx:reconciliation"
	if r.Components[key] == nil {
		r.Components[key] = map[string]string{}
	}
	return r.Components[key]
}

// 官方估值随批次留作参考，优先完成持仓、仓位和本地估值。
func (c Collector) recordValuationReference(ctx context.Context, wallet string, r *collection.Result) {
	deadline := time.Now().Add(5 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Add(-time.Second).Before(deadline) {
		deadline = end.Add(-time.Second)
	}
	if !time.Now().Before(deadline) {
		return
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	reference, err := c.accountValuation(ctx)
	if err != nil {
		return
	}
	evidence := accountEvidence(r)
	evidence["okxValuationAtMillis"] = reference.Ts
	evidence["okxAccountTotalUsd"] = reference.TotalBal
	evidence["okxWalletValueUsd"] = reference.Details[wallet]
}
