package holdingrequest

import (
	"context"
	"time"
)

// Quota describes one shared provider budget. Key must identify a fixed IP,
// endpoint or UID budget. Never include credentials or a signed URL.
type Quota struct {
	Key             string
	Window          time.Duration
	Limit, Reserved int
	Cost            int
}
type quotasKey struct{}

// AccountQuota scopes a shared UID budget to the stable bound account.
func AccountQuota(ctx context.Context, quota Quota) Quota {
	account, _ := ctx.Value(accountKey{}).(string)
	quota.Key += ":" + account
	return quota
}

func WithQuotas(ctx context.Context, quotas ...Quota) context.Context {
	return context.WithValue(ctx, quotasKey{}, quotas)
}

type quotaUsage struct {
	until      time.Time
	total, low int
}

// quotas checks all affected counters under one lock. A denied request doesn't
// charge any counter. Limits are fixed per key and window for the workspace.
func (g *Gate) quotas(scope string, rules []Quota, priority Priority, charge bool) *Failure {
	if len(rules) == 0 {
		return nil
	}
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var next time.Time
	seen := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule.Key == "" || seen[rule.Key] || rule.Window <= 0 || rule.Limit <= 0 ||
			rule.Reserved < 0 || rule.Reserved > rule.Limit || rule.Cost <= 0 || rule.Cost > rule.Limit ||
			priority != Normal && rule.Cost > rule.Limit-rule.Reserved {
			return &Failure{Code: CapacityUnavailable}
		}
		seen[rule.Key] = true
		u := s.quotas[rule.Key]
		if now.Before(u.until) && (rule.Cost > rule.Limit-u.total ||
			priority != Normal && rule.Cost > rule.Limit-rule.Reserved-u.low) && u.until.After(next) {
			next = u.until
		}
	}
	if !next.IsZero() {
		return &Failure{Code: RateLimited, RetryAt: next}
	}
	if charge {
		for key, used := range s.quotas {
			if !now.Before(used.until) {
				delete(s.quotas, key)
			}
		}
		if s.quotas == nil {
			s.quotas = make(map[string]quotaUsage)
		}
		for _, rule := range rules {
			u, exists := s.quotas[rule.Key]
			if !exists {
				u.until = now.Truncate(rule.Window).Add(rule.Window)
			}
			u.total += rule.Cost
			if priority != Normal {
				u.low += rule.Cost
			}
			s.quotas[rule.Key] = u
		}
	}
	return nil
}
