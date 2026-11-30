package okxapi

import (
	"context"
	"crypto/sha256"
	"time"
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

func (c *Client) cooldown(keys []cooldownKey) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldownRemaining(keys, time.Now())
}

func (c *Client) cooldownRemaining(keys []cooldownKey, now time.Time) time.Duration {
	var longest time.Duration
	for _, key := range keys {
		longest = max(longest, c.cooldowns[key].Sub(now))
	}
	return longest
}

func (c *Client) acquireBillsHistorySlot(ctx context.Context, keys []cooldownKey) (func(), error) {
	for ctx.Err() == nil {
		c.mu.Lock()
		now := time.Now()
		if delay := c.cooldownRemaining(keys, now); delay > 0 {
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
			return func() {
				c.mu.Lock()
				defer c.mu.Unlock()
				// 响应完整读取后才开始计算间隔，避免网络耗时压缩服务端请求间距。
				request.next = time.Now().Add(billHistoryInterval)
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

func (c *Client) throttle(keys []cooldownKey, delay time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for key, until := range c.cooldowns {
		if !until.After(now) {
			delete(c.cooldowns, key)
		}
	}
	until := now.Add(delay)
	for _, key := range keys {
		if c.cooldowns[key].Before(until) {
			c.cooldowns[key] = until
		}
		delay = max(delay, c.cooldowns[key].Sub(now))
	}
	return rateLimited{delay: delay}
}
