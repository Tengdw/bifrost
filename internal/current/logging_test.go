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
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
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

type logEntries chan string

func (entries logEntries) Write(p []byte) (int, error) {
	select {
	case entries <- string(p):
	default:
	}
	return len(p), nil
}

func TestExpiredPriceRoundLogsFailedPersistenceAndStatusUpdate(t *testing.T) {
	ctx, pool, account := independentRegressionAccount(t)
	entries := make(logEntries, 30)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(entries, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
		return collection.Result{ObservedAt: time.Now(), Complete: true, Items: []holdings.Item{
			{Wallet: "spot", Asset: "LOG-" + account, Key: "log", Class: "other", Quantity: decimal.NewFromInt(1)},
		}}, nil
	})
	singleSpotAccount(svc, account)
	svc.EnableIndependentSnapshots(nil)
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Round, timeouts.Price = 400*time.Millisecond, 2*time.Second
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, nil, 4, 4))
	svc.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		<-ctx.Done()
		pool.Close()
		return nil, ctx.Err()
	}
	refreshSpot(t, ctx, svc, account)
	want := map[string]bool{
		"record independent price failed":               true,
		"record independent price failure state failed": true,
	}
	for len(want) > 0 {
		select {
		case line := <-entries:
			var entry struct {
				Message              string `json:"msg"`
				Level, Reason, Scope string
			}
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.Level == "ERROR" && entry.Reason == "pool_closed" && entry.Scope == "shared" {
				delete(want, entry.Message)
			}
		case <-ctx.Done():
			t.Fatalf("missing redacted price persistence logs: %v", want)
		}
	}
}
