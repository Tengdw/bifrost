package holdingrequest

import (
	"cmp"
	"slices"
	"time"
)

// RequestStatus describes managed calls to one fixed route and account scope.
// It carries no request parameters, headers, bodies or upstream error text.
type RequestStatus struct {
	Exchange            string     `json:"exchange"`
	Route               string     `json:"route"`
	AccountID           string     `json:"accountId"`
	State               string     `json:"state"`
	Reason              string     `json:"reason"`
	LastFailureReason   string     `json:"lastFailureReason"`
	RetrySkippedReason  string     `json:"retrySkippedReason,omitempty"`
	LastExecutedAt      *time.Time `json:"lastExecutedAt"`
	LastSuccessAt       *time.Time `json:"lastSuccessAt"`
	DurationMS          *int64     `json:"durationMs"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	RetryCount          int        `json:"retryCount"`
	NextRetryAt         *time.Time `json:"nextRetryAt"`
}

type requestRecord struct {
	RequestStatus
	rateKey string
	latest  *requestRun
}

type requestRun struct {
	scope   *scopeGate
	record  *requestRecord
	retries int
	rateKey string
}

func (g *Gate) beginRequest(exchange, rateKey string, key endpoint, retries int) *requestRun {
	if key.path == "" {
		return nil
	}
	s := g.scope(exchange)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requests == nil {
		s.requests = make(map[endpoint]*requestRecord)
	}
	record := s.requests[key]
	if record == nil {
		record = &requestRecord{RequestStatus: RequestStatus{Exchange: exchange, Route: key.path, AccountID: key.account}}
		s.requests[key] = record
	}
	run := &requestRun{scope: s, record: record, retries: retries, rateKey: rateKey}
	if record.latest == nil {
		record.latest, record.rateKey = run, rateKey
		record.State, record.Reason, record.NextRetryAt, record.RetryCount = Queued, "", nil, 0
	}
	return run
}

func (r *requestRun) update(apply func(*RequestStatus)) {
	if r == nil {
		return
	}
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	if r.record.latest == r {
		apply(&r.record.RequestStatus)
	}
}

func (r *requestRun) wait(code string, at time.Time) {
	r.update(func(row *RequestStatus) {
		row.State, row.Reason, row.NextRetryAt = Waiting, DiagnosticCode(code), futureTime(at, time.Now())
	})
}

func (r *requestRun) send(count int, at time.Time) {
	if r == nil {
		return
	}
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	r.record.latest, r.record.rateKey = r, r.rateKey
	row := &r.record.RequestStatus
	row.State, row.Reason, row.NextRetryAt = Requesting, "", nil
	row.RetrySkippedReason = ""
	row.LastExecutedAt, row.DurationMS, row.RetryCount = &at, nil, count-r.retries
}

func (r *requestRun) finishSend(at time.Time, err error) {
	if r == nil {
		return
	}
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	now := time.Now().UTC()
	if err == nil && (r.record.LastSuccessAt == nil || now.After(*r.record.LastSuccessAt)) {
		r.record.LastSuccessAt = &now
	}
	if r.record.latest == r {
		duration := now.Sub(at).Milliseconds()
		r.record.DurationMS = &duration
		if err != nil {
			r.record.LastFailureReason = DiagnosticCode(Classified(err).Code)
		}
	}
}

func (r *requestRun) finishWithReason(err error, admissionReason string) {
	r.update(func(row *RequestStatus) {
		r.record.latest = nil
		row.State, row.Reason, row.NextRetryAt = "succeeded", "", nil
		row.RetrySkippedReason = DiagnosticCode(admissionReason)
		if err != nil {
			failure := Classified(err)
			row.State, row.Reason = "failed", DiagnosticCode(failure.Code)
			row.NextRetryAt = futureTime(failure.RetryAt, time.Now())
		}
	})
}

func futureTime(at, now time.Time) *time.Time {
	if !at.After(now) {
		return nil
	}
	return &at
}

// RequestStatuses reads the same cooldown and probe state used to admit calls.
func (g *Gate) RequestStatuses() []RequestStatus {
	g.mu.Lock()
	scopes := make([]*scopeGate, 0, len(g.scopes))
	for _, scope := range g.scopes {
		scopes = append(scopes, scope)
	}
	g.mu.Unlock()
	result := []RequestStatus{}
	now := time.Now()
	for _, scope := range scopes {
		scope.mu.Lock()
		for key, record := range scope.requests {
			row := record.RequestStatus
			if row.NextRetryAt != nil {
				row.NextRetryAt = futureTime(*row.NextRetryAt, now)
			}
			c := scope.circuits[key]
			if c != nil {
				row.ConsecutiveFailures = c.ConsecutiveFailures
			}
			switch {
			case scope.ban != nil:
				row.State, row.Reason = cooldownState("exchange_banned", scope.ban.until, scope.probe != nil, now), ExchangeBanned
				row.NextRetryAt = futureTime(scope.ban.until, now)
			case scope.rateUntil(record.rateKey).After(now):
				row.State, row.Reason = "rate_limited", RateLimited
				row.NextRetryAt = futureTime(scope.rateUntil(record.rateKey), now)
			case c != nil && c.retryAfter.After(now):
				row.State, row.Reason = "rate_limited", RateLimited
				row.NextRetryAt = futureTime(c.retryAfter, now)
			case c != nil && !c.RetryAt.IsZero():
				row.State, row.Reason = cooldownState("circuit_open", c.RetryAt, c.Probing, now), CircuitOpen
				row.NextRetryAt = futureTime(c.RetryAt, now)
			case row.Reason == RateLimited && row.NextRetryAt != nil:
				row.State = "rate_limited"
			}
			result = append(result, row)
		}
		scope.mu.Unlock()
	}
	slices.SortFunc(result, func(a, b RequestStatus) int {
		return cmp.Or(cmp.Compare(a.Exchange, b.Exchange), cmp.Compare(a.Route, b.Route), cmp.Compare(a.AccountID, b.AccountID))
	})
	return result
}

func cooldownState(blocked string, until time.Time, probing bool, now time.Time) string {
	switch {
	case probing:
		return "probing"
	case until.After(now):
		return blocked
	default:
		return "awaiting_probe"
	}
}

// DiagnosticCode permits only classifications defined by the executor.
func DiagnosticCode(code string) string {
	switch code {
	case "":
		return ""
	case Timeout, Canceled, Panicked, CircuitOpen, CapacityUnavailable, ConnectionInterrupted,
		UpstreamUnavailable, RateLimited, ExchangeBanned, PermissionDenied, InvalidResponse,
		RequestFailed, WindowExpired, CooldownUnavailable:
		return code
	default:
		return RequestFailed
	}
}
