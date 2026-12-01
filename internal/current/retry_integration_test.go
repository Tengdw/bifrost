package current

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	if findTask(readTasks(reloaded, http.MethodGet, "/api/v1/sync/active", "", http.StatusOK)) != nil {
		t.Fatal("terminal task returned in active list")
	}
}
