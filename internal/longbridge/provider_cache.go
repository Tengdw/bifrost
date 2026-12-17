package longbridge

import (
	"context"
	"sync"

	"bifrost/internal/holdingrequest"
)

type providerCache[K comparable, V any] struct {
	mu      sync.Mutex
	values  map[K]V
	loading map[K]*providerLoad[V]
	keys    []K
	limit   int
}

type providerLoad[V any] struct {
	done  chan struct{}
	value V
	ok    bool
	err   error
}

func newProviderCache[K comparable, V any](limit int) providerCache[K, V] {
	return providerCache[K, V]{
		values:  make(map[K]V),
		loading: make(map[K]*providerLoad[V]),
		limit:   limit,
	}
}

// get 合并同键的在途查询。失败的结果可在下次调用重试。
func (c *providerCache[K, V]) get(ctx context.Context, key K, load func() (V, bool, error)) (V, bool, error) {
	var zero V
	if ctx.Err() != nil {
		return zero, false, ctx.Err()
	}
	c.mu.Lock()
	if value, ok := c.values[key]; ok {
		c.mu.Unlock()
		return value, true, nil
	}
	if pending := c.loading[key]; pending != nil {
		c.mu.Unlock()
		select {
		case <-pending.done:
			return pending.value, pending.ok, pending.err
		case <-ctx.Done():
			return zero, false, ctx.Err()
		}
	}
	pending := &providerLoad[V]{done: make(chan struct{})}
	c.loading[key] = pending
	c.mu.Unlock()

	var value V
	var ok bool
	err := holdingrequest.Run(ctx, func(context.Context) (err error) {
		value, ok, err = load()
		return err
	})
	if err != nil {
		value, ok = zero, false
	}
	c.mu.Lock()
	if ok {
		if len(c.keys) == c.limit {
			delete(c.values, c.keys[0])
			c.keys = c.keys[1:]
		}
		c.values[key] = value
		c.keys = append(c.keys, key)
	}
	pending.value, pending.ok, pending.err = value, ok, err
	delete(c.loading, key)
	close(pending.done)
	c.mu.Unlock()
	return value, ok, err
}
