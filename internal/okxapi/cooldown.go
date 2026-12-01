package okxapi

import (
	"context"
	"crypto/sha256"
	"net/http"
	"time"

	"bifrost/internal/holdingrequest"
)

type cooldownKey struct {
	domain    string
	path      string
	accountID string
	keyHash   [32]byte
}

const billHistoryInterval = 1100 * time.Millisecond

type billHistoryRequest struct {
	done chan struct{}
	next time.Time
}

func cooldownKeys(domain, path string, credentials Credentials) []cooldownKey {
	keys := []cooldownKey{{domain: domain, path: path, keyHash: sha256.Sum256([]byte(credentials.APIKey))}}
	if credentials.AccountID != "" {
		keys = append(keys, cooldownKey{domain: domain, path: path, accountID: credentials.AccountID})
	}
	return keys
}

func (c *Client) cooldownUntil(keys []cooldownKey) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latestCooldown(keys)
}

func (c *Client) latestCooldown(keys []cooldownKey) time.Time {
	var latest time.Time
	for _, key := range keys {
		if until := c.cooldowns[key]; until.After(latest) {
			latest = until
		}
	}
	return latest
}

func (c *Client) acquireBillsHistorySlot(ctx context.Context, keys []cooldownKey, managed bool) (func(bool), error) {
	for ctx.Err() == nil {
		c.mu.Lock()
		now := time.Now()
		// 持仓通过重试器检查同一冷却，保留等待进度和请求额度。
		if delay := c.latestCooldown(keys).Sub(now); !managed && delay > 0 {
			c.mu.Unlock()
			return nil, rateLimited{delay: delay}
		}
		var inFlight <-chan struct{}
		var wait time.Duration
		for _, key := range keys {
			if request := c.billRequests[key]; request != nil {
				if request.done != nil {
					inFlight = request.done
					break
				}
				wait = max(wait, request.next.Sub(now))
			}
		}
		if inFlight == nil && wait <= 0 {
			if c.billRequests == nil {
				c.billRequests = make(map[cooldownKey]*billHistoryRequest)
			}
			for key, request := range c.billRequests {
				if request.done == nil && !request.next.After(now) {
					delete(c.billRequests, key)
				}
			}
			request := &billHistoryRequest{done: make(chan struct{})}
			for _, key := range keys {
				c.billRequests[key] = request
			}
			c.mu.Unlock()
			return func(sent bool) {
				c.mu.Lock()
				defer c.mu.Unlock()
				// 响应完整读取后才开始计算间隔，避免网络耗时压缩服务端请求间距。
				if sent {
					request.next = time.Now().Add(billHistoryInterval)
				}
				close(request.done)
				request.done = nil
			}, nil
		}
		c.mu.Unlock()

		if inFlight != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-inFlight:
			}
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, ctx.Err()
}

func (c *Client) throttle(keys []cooldownKey, retryAfter string, managed bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	failure := holdingrequest.HTTPFailure(http.StatusTooManyRequests, retryAfter, now)
	for key, until := range c.cooldowns {
		if !until.After(now) {
			delete(c.cooldowns, key)
		}
	}
	if latest := c.latestCooldown(keys); latest.After(failure.RetryAt) {
		failure.RetryAt = latest
	}
	if failure.RetryAt.After(now) {
		for _, key := range keys {
			c.cooldowns[key] = failure.RetryAt
		}
	}
	if managed {
		return failure
	}
	return rateLimited{delay: failure.RetryAt.Sub(now)}
}
