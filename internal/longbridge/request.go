package longbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"bifrost/internal/holdingrequest"
	lbhttp "github.com/longbridge/openapi-go/http"
)

func marketRequest[T any](ctx context.Context, path string, send func(context.Context) (T, error)) (T, error) {
	if budget, _ := ctx.Value(targetBudgetKey{}).(*marketBudget); budget != nil {
		bounded, cancel := budget.source(ctx, path)
		defer cancel()
		ctx = bounded
	}
	if !holdingrequest.Active(ctx) {
		ctx, cancel := context.WithTimeout(ctx, lbhttp.DefaultTimeout)
		defer cancel()
		return send(ctx)
	}
	ctx = holdingrequest.WithEndpoint(ctx, path, "")
	ctx = holdingrequest.WithDefaultOperation(ctx, holdingrequest.EquityQuote, 0)
	var result T
	err := holdingrequest.Do(ctx, "longbridge", "quote", nil, func(ctx context.Context) (err error) {
		result, err = send(ctx)
		return err
	})
	return result, err
}

type managedQuoteTransport struct{ next http.RoundTripper }

func (t managedQuoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if !holdingrequest.Active(req.Context()) {
		return resp, err
	}
	if err != nil {
		return nil, holdingrequest.TransportFailure(err)
	}
	defer resp.Body.Close()
	now := time.Now()
	retryAfter := resp.Header.Get("Retry-After")
	if resp.StatusCode != http.StatusOK {
		return nil, holdingrequest.HTTPFailure(resp.StatusCode, retryAfter, now)
	}

	// SDK 默认会自行重试网关限频。在交给 SDK 解码前识别该状态，
	// 让等待释放请求名额，并与同钱包的其他分页共用重试额度。
	const maxQuoteBody = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxQuoteBody+1))
	if err != nil {
		return nil, holdingrequest.TransportFailure(err)
	}
	var envelope struct{ Code json.RawMessage }
	if len(body) > maxQuoteBody || json.Unmarshal(body, &envelope) != nil {
		return nil, holdingrequest.DecodeFailure(err)
	}
	code := strconv.Itoa(lbhttp.CodeGatewayRateLimited)
	if string(envelope.Code) == code || string(envelope.Code) == strconv.Quote(code) {
		return nil, holdingrequest.HTTPFailure(http.StatusTooManyRequests, retryAfter, now)
	}
	copy := *resp
	copy.Body = io.NopCloser(bytes.NewReader(body))
	return &copy, nil
}
