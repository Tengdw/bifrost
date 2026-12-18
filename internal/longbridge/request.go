package longbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/holdingrequest"
	lbhttp "github.com/longbridge/openapi-go/http"
)

func marketRequest[T any](ctx context.Context, path string, send func(context.Context) (T, error)) (T, error) {
	var retryDeadline time.Time
	var firstFailureRetryWindow time.Duration
	if budget, _ := ctx.Value(targetBudgetKey{}).(*marketBudget); budget != nil {
		bounded, cancel, cutoff, retryWindow := budget.source(ctx, path)
		defer cancel()
		ctx, retryDeadline, firstFailureRetryWindow = bounded, cutoff, retryWindow
	}
	if !holdingrequest.Active(ctx) {
		ctx, cancel := context.WithTimeout(ctx, lbhttp.DefaultTimeout)
		defer cancel()
		return send(ctx)
	}
	ctx = holdingrequest.WithEndpoint(ctx, path, "")
	ctx = holdingrequest.WithDefaultOperation(ctx, holdingrequest.EquityQuote, 0)
	var result T
	err := holdingrequest.DoWithRetryDeadline(ctx, "longbridge", path, retryDeadline, firstFailureRetryWindow, func(ctx context.Context) (err error) {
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
	if resp.StatusCode == http.StatusTooManyRequests {
		var envelope struct{ Code json.RawMessage }
		// Longbridge documents 429002 as API-specific. IP, unified gateway
		// and unclassified 429 responses retain the shared quote cooldown.
		shared := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&envelope) != nil ||
			!matchesQuoteCode(envelope.Code, "429002")
		return nil, quoteRateLimit(retryAfter, now, shared)
	}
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
	if matchesQuoteCode(envelope.Code, code) {
		return nil, quoteRateLimit(retryAfter, now, true)
	}
	copy := *resp
	copy.Body = io.NopCloser(bytes.NewReader(body))
	return &copy, nil
}

func quoteRateLimit(retryAfter string, now time.Time, shared bool) *holdingrequest.Failure {
	failure := holdingrequest.HTTPFailure(http.StatusTooManyRequests, retryAfter, now)
	// The Longbridge gateway also sends duration strings, such as "1.5s".
	if delay, err := time.ParseDuration(strings.TrimSpace(retryAfter)); err == nil && delay >= 0 {
		failure.RetryAt = now.Add(delay)
	}
	failure.SharedRateLimit = shared
	return failure
}

func matchesQuoteCode(raw json.RawMessage, code string) bool {
	return string(raw) == code || string(raw) == strconv.Quote(code)
}
