package holdingrequest

import (
	"context"
	"time"
)

const (
	failureThreshold = 5
	circuitCooldown  = 5 * time.Minute
)

type endpointKey struct{}
type endpoint struct{ path, account string }

// WithEndpoint uses a fixed route and internal account ID. An empty account identifies a public route.
func WithEndpoint(ctx context.Context, path, account string) context.Context {
	return context.WithValue(ctx, endpointKey{}, endpoint{path: path, account: account})
}

type accountKey struct{}

func WithAccount(ctx context.Context, account string) context.Context {
	return context.WithValue(ctx, accountKey{}, account)
}

func WithPrivateEndpoint(ctx context.Context, path string) context.Context {
	account, _ := ctx.Value(accountKey{}).(string)
	return WithEndpoint(ctx, path, account)
}

type CircuitStatus struct {
	ConsecutiveFailures int
	RetryAt             time.Time
	Probing             bool
}

type circuit struct {
	CircuitStatus
	generation uint64
	retryAfter time.Time
}

type circuitAttempt struct {
	key        endpoint
	generation uint64
	probe      bool
}

func (s *scopeGate) circuitFailure(key endpoint, now time.Time) *Failure {
	if c := s.circuits[key]; c != nil && (now.Before(c.RetryAt) || c.Probing) {
		return &Failure{Code: CircuitOpen, RetryAt: c.RetryAt}
	}
	return nil
}

// Circuit reports endpoint health without exposing account credentials or request URLs.
func (g *Gate) Circuit(exchange, path, account string) CircuitStatus {
	s := g.scope(exchange)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.circuits[endpoint{path, account}]; c != nil {
		return c.CircuitStatus
	}
	return CircuitStatus{}
}

func (g *Gate) claimCircuit(scope string, key endpoint) (circuitAttempt, *Failure) {
	if key.path == "" {
		return circuitAttempt{}, nil
	}
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.circuitFailure(key, time.Now()); err != nil {
		return circuitAttempt{}, err
	}
	c := s.circuits[key]
	if c == nil {
		c = &circuit{}
		if s.circuits == nil {
			s.circuits = make(map[endpoint]*circuit)
		}
		s.circuits[key] = c
	}
	c.Probing = !c.RetryAt.IsZero()
	return circuitAttempt{key: key, generation: c.generation, probe: c.Probing}, nil
}

func (g *Gate) finishCircuit(scope string, attempt circuitAttempt, err error) {
	if attempt.key.path == "" {
		return
	}
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.circuits[attempt.key]
	if c.generation != attempt.generation {
		return
	}
	failure := Classified(err)
	if failure.Code != ExchangeBanned && failure.Code != RateLimited && failure.RetryAt.After(c.retryAfter) {
		c.retryAfter = failure.RetryAt
	}
	switch {
	case err == nil:
		c.Probing = false
		c.RetryAt = time.Time{}
		c.ConsecutiveFailures = 0
	case failure.Code == Canceled:
		c.Probing = false
	case failure.Code == ExchangeBanned || failure.Code == RateLimited:
		// 共享限额独立跟踪；限频响应不能证明接口已恢复。
		c.Probing = false
	default:
		c.ConsecutiveFailures++
		if attempt.probe || c.ConsecutiveFailures >= failureThreshold {
			c.Probing = false
			c.generation++
			c.RetryAt = time.Now().Add(circuitCooldown)
		}
	}
}

func (g *Gate) pendingCircuit(scope string, key endpoint) *Failure {
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.circuitFailure(key, time.Now())
}

func (g *Gate) retryAfter(scope string, key endpoint) blocked {
	s := g.scope(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.circuits[key]; c != nil && c.retryAfter.After(time.Now()) {
		return blocked{failure: &Failure{Code: RateLimited, RetryAt: c.retryAfter}}
	}
	return blocked{}
}
