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
	managed := holdingrequest.Active(req.Context())
	if !managed && (err != nil || resp.StatusCode != http.StatusOK) {
		return resp, err
	}
	if err != nil {
		return nil, holdingrequest.TransportFailure(err)
	}
	defer resp.Body.Close()
	now := time.Now()
	retryAfter := resp.Header.Get("Retry-After")
	if resp.StatusCode == http.StatusTooManyRequests {
		var envelope quoteEnvelope
		// Longbridge documents 429002 as API-specific. IP, unified gateway
		// and unclassified 429 responses retain the shared quote cooldown.
		shared := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&envelope) != nil ||
			!matchesQuoteCode(envelope.code, "429002")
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
	var envelope quoteEnvelope
	if len(body) > maxQuoteBody || json.Unmarshal(body, &envelope) != nil {
		return nil, holdingrequest.DecodeFailure(nil)
	}
	if err := validateSDKQuoteData(req.URL.Path, envelope.data); err != nil {
		return nil, holdingrequest.DecodeFailure(err)
	}
	code := strconv.Itoa(lbhttp.CodeGatewayRateLimited)
	if managed && matchesQuoteCode(envelope.code, code) {
		return nil, quoteRateLimit(retryAfter, now, true)
	}
	copy := *resp
	copy.Body = io.NopCloser(bytes.NewReader(body))
	return &copy, nil
}

type quoteEnvelope struct {
	code, data json.RawMessage
}

func (e *quoteEnvelope) UnmarshalJSON(raw []byte) error {
	var fields quoteFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return holdingrequest.DecodeFailure(nil)
	}
	// The SDK decodes the envelope with case-insensitive struct fields.
	// Match its field names without allowing a later spelling to replace one.
	seen := make(map[string]bool, 4)
	for name, value := range fields {
		key := strings.ToLower(name)
		switch key {
		case "code", "data", "message", "traceid":
			if seen[key] {
				return holdingrequest.DecodeFailure(nil)
			}
			seen[key] = true
			switch key {
			case "code":
				e.code = value
			case "data":
				e.data = value
			}
		}
	}
	return nil
}

// The SDK normalizes calendar and static-info objects through maps before
// ProtoJSON decoding. Check the raw objects before any fields can be overwritten.
func validateSDKQuoteData(path string, data json.RawMessage) error {
	if len(data) == 0 {
		return nil
	}
	switch path {
	case "/quote/markets/trading-days":
		var fields quoteFields
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if _, err := fields.field("trade_day", "tradeDay"); err != nil {
			return err
		}
		_, err := fields.field("half_trade_day", "halfTradeDay")
		return err
	case "/quote/static-info":
		var fields quoteFields
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		raw, err := fields.field("secu_static_info", "secuStaticInfo")
		if err != nil || raw == nil {
			return err
		}
		var rows []quoteFields
		return json.Unmarshal(raw, &rows)
	}
	return nil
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
