package current

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHoldingSyncAPIPersistsRetryDiagnostics(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	account := uuid()
	if _, err := db.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'retry test',now()-interval '1 minute')", account, "retry-"+account); err != nil {
		t.Fatal(err)
	}
	calls := 0
	svc := NewService(ctx, db, func(ctx context.Context, _, _ string, _ *collection.PriceBook) (collection.Result, error) {
		ctx = holdingrequest.WithPrivateEndpoint(ctx, "/sapi/v1/earn/locked")
		ctx = holdingrequest.WithOperation(ctx, holdingrequest.EarnLocked, 3)
		err := holdingrequest.Do(ctx, holdingrequest.BinanceScope, holdingrequest.BinanceScope, nil, func(context.Context) error {
			calls++
			if calls == 1 {
				return holdingrequest.HTTPFailure(http.StatusTooManyRequests, "2", time.Now())
			}
			return nil
		})
		return collection.Result{ObservedAt: BatchTime(ctx), Complete: true}, err
	})
	svc.SetRequestGate(holdingrequest.NewGate(nil))
	svc.Validate = func(context.Context, string) error { return nil }
	readTasks := func(s *Service, method, path, body string, status int) []Task {
		t.Helper()
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
		var tasks []Task
		if response.Code != status || json.Unmarshal(response.Body.Bytes(), &tasks) != nil {
			t.Fatalf("%s %s returned %d: %s", method, path, response.Code, response.Body.String())
		}
		return tasks
	}
	request := `{"accountIds":["` + account + `"],"wallets":["earn"]}`
	started := readTasks(svc, http.MethodPost, "/api/v1/refresh", request, http.StatusAccepted)
	if len(started) != 1 || started[0].RequestPhase == nil || *started[0].RequestPhase != holdingrequest.Queued {
		t.Fatalf("new task was not queued: %+v", started)
	}
	batch := started[0].Batch
	findTask := func(tasks []Task) *Task {
		for i := range tasks {
			if tasks[i].Batch == batch && tasks[i].Account == account {
				return &tasks[i]
			}
		}
		return nil
	}
	verifyDiagnosis := func(task *Task, count int) {
		t.Helper()
		if task == nil || task.RetryStage == nil || *task.RetryStage != holdingrequest.EarnLocked ||
			task.RetryPage == nil || *task.RetryPage != 3 || task.RetryCount != count ||
			task.RetryReason == nil || *task.RetryReason != holdingrequest.RateLimited {
			t.Fatalf("expected %d retries and an earn_locked page 3 diagnosis: %+v", count, task)
		}
	}
	waiting := false
	for ctx.Err() == nil {
		task := findTask(readTasks(svc, http.MethodGet, "/api/v1/sync/active", "", http.StatusOK))
		if task != nil && task.RequestPhase != nil && *task.RequestPhase == holdingrequest.Waiting {
			verifyDiagnosis(task, 0)
			diag := historyRequest(t, svc, "/api/v1/sync/diagnostics")
			assertHistoryJSON(t, diag, `"state":"rate_limited"`, `"lastSuccessAt":null`, `"route":"/sapi/v1/earn/locked"`)
			if task.NextRetryAt == nil {
				t.Fatal("active cooldown is missing its scheduled time")
			}
			waiting = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("active status did not report the cooldown")
	}
	statusPath := "/api/v1/sync/" + batch
	for ctx.Err() == nil {
		task := findTask(readTasks(svc, http.MethodGet, statusPath, "", http.StatusOK))
		if task != nil && task.State != "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	reloaded := NewService(ctx, db, nil)
	final := findTask(readTasks(reloaded, http.MethodGet, statusPath, "", http.StatusOK))
	verifyDiagnosis(final, 1)
	if final.State != "succeeded" || final.RequestPhase != nil || final.NextRetryAt != nil {
		t.Fatalf("terminal status still indicates a request in progress: %+v", final)
	}
	assertHistoryJSON(t, historyRequest(t, reloaded, "/api/v1/sync/diagnostics"),
		`"wallet":"earn"`, `"state":"succeeded"`, `"retryCount":1`, `"reason":"rate_limited"`)
	if findTask(readTasks(reloaded, http.MethodGet, "/api/v1/sync/active", "", http.StatusOK)) != nil {
		t.Fatal("terminal task returned in active list")
	}
}

func TestCollectionDiagnosticsRedactsRejectedRequest(t *testing.T) {
	_, pool := independentHistoryFixture(t)
	id := historyAccount(t, pool, time.Now().Add(-time.Hour))
	const detail = "sentinel-token apiKey=synthetic signature=synthetic bills=SYNTHETIC-BILL"
	var logs diagnosticLogBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	svc := NewService(ctx, pool, func(ctx context.Context, _, _ string, _ *collection.PriceBook) (collection.Result, error) {
		ctx = holdingrequest.WithPrivateEndpoint(ctx, "/api/v3/account")
		err := holdingrequest.Do(ctx, holdingrequest.BinanceScope, holdingrequest.BinanceScope, nil, func(context.Context) error {
			return errors.Join(&holdingrequest.Failure{Code: holdingrequest.PermissionDenied}, errors.New(detail))
		})
		return collection.Result{}, err
	})
	svc.SetRequestGate(holdingrequest.NewGate(nil))
	svc.Validate = func(context.Context, string) error { return nil }
	tasks, err := svc.Refresh(ctx, []string{id}, []string{"spot"})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("refresh failed: %v", err)
	}
	for ctx.Err() == nil {
		rows, err := svc.Status(ctx, tasks[0].Batch)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && rows[0].State == "failed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	rec := historyRequest(t, svc, "/api/v1/sync/diagnostics")
	if strings.Contains(rec.Body.String(), "sentinel-token") || strings.Contains(rec.Body.String(), "SYNTHETIC-BILL") {
		t.Fatal("raw request failure reached the diagnostics response")
	}
	var diagnostic collectionDiagnosis
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diagnostic) != nil ||
		len(diagnostic.Requests) != 1 {
		t.Fatalf("did not read a request diagnosis: HTTP %d", rec.Code)
	}
	request := diagnostic.Requests[0]
	if request.Route != "/api/v3/account" || request.AccountID != id || request.Reason != holdingrequest.PermissionDenied {
		t.Fatalf("unexpected sanitized request status: %+v", request)
	}
	for !strings.Contains(logs.String(), "collection batch finished") {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Contains(logs.String(), "sentinel-token") || strings.Contains(logs.String(), "SYNTHETIC-BILL") {
		t.Fatal("raw request failure reached the logs")
	}
}

type diagnosticLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *diagnosticLogBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *diagnosticLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
