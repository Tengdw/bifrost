package current

import (
	"slices"
	"strings"
	"sync"
	"time"

	"bifrost/internal/valuation"
)

const valuationAnchorLifetime = 30 * time.Minute
const maxValuationAnchors = 128

type valuationAnchorKey struct {
	targetAt, asOf time.Time
	accountIDs     string
}

func newValuationAnchorKey(targetAt, asOf time.Time, selected []string) valuationAnchorKey {
	ids := slices.Clone(selected)
	slices.Sort(ids)
	return valuationAnchorKey{targetAt.UTC(), asOf.UTC(), strings.Join(ids, ",")}
}

type pinnedValuation struct {
	id        string
	result    valuation.Result
	expiresAt time.Time
}

type valuationResponse struct {
	valuation.Overview
	ValuationID string `json:"valuationId"`
}

func (p pinnedValuation) response() valuationResponse {
	return valuationResponse{Overview: p.result.Overview(), ValuationID: p.id}
}

// 保留主卡实际读到的结果。观察时间早于截止时间的事务仍可能在主卡返回后才提交。
type valuationAnchors struct {
	mu      sync.Mutex
	entries map[valuationAnchorKey]pinnedValuation
}

func (a *valuationAnchors) get(key valuationAnchorKey, now time.Time) (pinnedValuation, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	pin, found := a.entries[key]
	return pin, found && now.Before(pin.expiresAt)
}

func (a *valuationAnchors) save(key valuationAnchorKey, result valuation.Result, now time.Time) pinnedValuation {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pin, ok := a.entries[key]; ok && now.Before(pin.expiresAt) {
		// 并发请求使用最先发布的结果。
		return pin
	}
	if a.entries == nil {
		a.entries = make(map[valuationAnchorKey]pinnedValuation)
	}
	var oldestKey valuationAnchorKey
	var oldestExpiry time.Time
	for k, pin := range a.entries {
		if !now.Before(pin.expiresAt) {
			delete(a.entries, k)
		} else if oldestExpiry.IsZero() || pin.expiresAt.Before(oldestExpiry) {
			oldestKey, oldestExpiry = k, pin.expiresAt
		}
	}
	if len(a.entries) >= maxValuationAnchors {
		delete(a.entries, oldestKey)
	}
	pin := pinnedValuation{id: uuid(), result: result, expiresAt: now.Add(valuationAnchorLifetime)}
	a.entries[key] = pin
	return pin
}
