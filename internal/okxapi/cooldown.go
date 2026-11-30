package okxapi

import (
	"crypto/sha256"
	"time"
)

type cooldownKey struct {
	domain    string
	path      string
	accountID string
	keyHash   [32]byte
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
	now := time.Now()
	var longest time.Duration
	for _, key := range keys {
		longest = max(longest, c.cooldowns[key].Sub(now))
	}
	return longest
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
