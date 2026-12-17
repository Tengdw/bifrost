package holdingrequest

import (
	"context"
	"net/http"
	"time"
)

const defaultRequestTimeout = 10 * time.Second

// Run 隔离当前执行入口。回调必须传递 ctx 并遵守取消，结果仅能在 Run 成功后提交。
func Run(ctx context.Context, work func(context.Context) error) error {
	if err := protect(ctx, work); err != nil {
		return err
	}
	return ctx.Err()
}

func protect(ctx context.Context, work func(context.Context) error) (err error) {
	defer func() {
		if recover() != nil {
			err = &Failure{Code: Panicked}
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	return work(ctx)
}

// HTTPClient lets the managed request deadline cover the full response,
// including the body. Other callers retain the adapter's client timeout.
func HTTPClient(ctx context.Context, client *http.Client) *http.Client {
	if ctx.Value(managedRequestKey{}) == nil {
		return client
	}
	copy := *client
	copy.Timeout = 0
	return &copy
}
