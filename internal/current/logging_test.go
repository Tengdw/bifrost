package current

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"bifrost/internal/binance"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBatchLogsFailedPersistence(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgres://synthetic@localhost/test")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(old)
	service := NewService(ctx, pool, func(context.Context, string, string, *binance.PriceBook) (binance.Result, error) {
		return binance.Result{Complete: true, ObservedAt: BatchTime(ctx)}, nil
	})
	batch := uuid()
	service.runBatch([]Task{{Batch: batch, Account: uuid(), Wallet: "spot"}}, time.Now(), time.Time{}, manualRefresh, false, nil)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected two storage failures and one summary, got %d", len(lines))
	}
	for i, line := range lines {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil || e["batch_id"] != batch {
			t.Fatal("invalid batch log entry", err)
		}
		if i < 2 && (e["level"] != "ERROR" || e["reason"] != "pool_closed") {
			t.Fatal("missing storage failure details", e)
		}
		if i == 2 && (e["level"] != "INFO" || e["failed"] != float64(1) || e["succeeded"] != float64(0)) {
			t.Fatal("incorrect batch summary", e)
		}
	}
}
