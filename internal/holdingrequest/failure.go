// Package holdingrequest controls individual read requests within a holdings batch.
package holdingrequest

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	Timeout               = "timeout"
	Canceled              = "canceled"
	Panicked              = "panic"
	CircuitOpen           = "circuit_open"
	CapacityUnavailable   = "capacity_unavailable"
	ConnectionInterrupted = "connection_interrupted"
	UpstreamUnavailable   = "upstream_unavailable"
	RateLimited           = "rate_limited"
	ExchangeBanned        = "exchange_banned"
	PermissionDenied      = "permission_denied"
	InvalidResponse       = "invalid_response"
	RequestFailed         = "request_failed"
	WindowExpired         = "window_expired"
	CooldownUnavailable   = "cooldown_unavailable"
)

type Failure struct {
	Code    string
	RetryAt time.Time
	// SharedRateLimit applies the Retry-After to every route in the provider scope.
	SharedRateLimit bool
}

func (f *Failure) Error() string {
	switch f.Code {
	case CapacityUnavailable:
		return "后台任务容量不足"
	case CircuitOpen:
		return "交易所接口熔断冷却中"
	case Panicked:
		return "采集执行异常"
	case Canceled:
		return "采集已取消"
	case Timeout:
		return "交易所请求超时"
	case ConnectionInterrupted:
		return "交易所连接中断或传输截断"
	case UpstreamUnavailable:
		return "交易所暂时不可用"
	case RateLimited:
		return "交易所请求限频"
	case ExchangeBanned:
		return "交易所封禁冷却中"
	case PermissionDenied:
		return "交易所拒绝请求，请检查只读权限"
	case InvalidResponse:
		return "交易所响应或持仓数据无效"
	case WindowExpired:
		return "本批采集窗口不足"
	case CooldownUnavailable:
		return "交易所封禁状态保存失败"
	default:
		return "交易所请求失败"
	}
}

// RecordedFailureCode recognizes the canonical messages stored by wallet collection.
func RecordedFailureCode(message string) string {
	for _, code := range []string{
		Timeout, Canceled, Panicked, CircuitOpen, CapacityUnavailable, ConnectionInterrupted,
		UpstreamUnavailable, RateLimited, ExchangeBanned, PermissionDenied, InvalidResponse,
		RequestFailed, WindowExpired, CooldownUnavailable,
	} {
		if (&Failure{Code: code}).Error() == message {
			return code
		}
	}
	return ""
}

func Classified(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	if errors.Is(err, context.Canceled) {
		return &Failure{Code: Canceled}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Failure{Code: Timeout}
	}
	return &Failure{Code: RequestFailed}
}

// MergeSourceFailures preserves the most actionable diagnosis and the latest
// provider cooldown independently. Keep the underlying evidence errors searchable.
func MergeSourceFailures(err error) error {
	var selected *Failure
	var retryAt time.Time
	var shared bool
	var visit func(error)
	visit = func(err error) {
		switch cause := err.(type) {
		case *Failure:
			if selected == nil || sourceFailurePriority(cause.Code) > sourceFailurePriority(selected.Code) {
				selected = cause
			}
			if cause.RetryAt.After(retryAt) {
				retryAt = cause.RetryAt
			}
			shared = shared || cause.SharedRateLimit
		case interface{ Unwrap() []error }:
			for _, child := range cause.Unwrap() {
				visit(child)
			}
		default:
			if child := errors.Unwrap(err); child != nil {
				visit(child)
			}
		}
	}
	visit(err)
	if selected == nil {
		return err
	}
	merged := *selected
	merged.RetryAt, merged.SharedRateLimit = retryAt, shared
	return errors.Join(&merged, err)
}

func sourceFailurePriority(code string) int {
	switch code {
	case ExchangeBanned, CooldownUnavailable:
		return 4
	case PermissionDenied:
		return 3
	case Timeout, WindowExpired:
		return 2
	case RateLimited:
		return 1
	default:
		return 0
	}
}

// HTTPFailure records only the status classification and a safe retry deadline.
func HTTPFailure(status int, header string, now time.Time) *Failure {
	switch status {
	case http.StatusTooManyRequests:
		return &Failure{Code: RateLimited, RetryAt: RetryAfter(header, now, time.Minute)}
	case http.StatusTeapot:
		return &Failure{Code: ExchangeBanned, RetryAt: RetryAfter(header, now, 5*time.Minute)}
	case http.StatusRequestTimeout:
		return &Failure{Code: Timeout, RetryAt: RetryAfter(header, now, 0)}
	case http.StatusUnauthorized, http.StatusForbidden:
		return &Failure{Code: PermissionDenied}
	default:
		if status >= 500 && status <= 599 {
			return &Failure{Code: UpstreamUnavailable, RetryAt: RetryAfter(header, now, 0)}
		}
		return &Failure{Code: RequestFailed}
	}
}

func RetryAfter(header string, now time.Time, fallback time.Duration) time.Time {
	header = strings.TrimSpace(header)
	const maxSeconds = int64((1<<63 - 1) / time.Second)
	if seconds, err := strconv.ParseInt(header, 10, 64); err == nil && seconds >= 0 {
		return now.Add(time.Duration(min(seconds, maxSeconds)) * time.Second)
	}
	if at, err := http.ParseTime(header); err == nil {
		if at.Before(now) {
			return now
		}
		return at
	}
	if fallback == 0 {
		return time.Time{}
	}
	return now.Add(fallback)
}

// TransportFailure drops URL and transport details because they may contain signed queries.
func TransportFailure(err error) *Failure {
	if f := Classified(err); f.Code != RequestFailed {
		return f
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return &Failure{Code: Timeout}
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &Failure{Code: ConnectionInterrupted}
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsTemporary {
		return &Failure{Code: ConnectionInterrupted}
	}
	return &Failure{Code: RequestFailed}
}

func DecodeFailure(err error) *Failure {
	return &Failure{Code: InvalidResponse}
}

// InvalidData tags a collector's terminal data validation error without retrying it.
func InvalidData(ctx context.Context, err error) error {
	var failure *Failure
	if !Active(ctx) || errors.As(err, &failure) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.Join(&Failure{Code: InvalidResponse}, err)
}
