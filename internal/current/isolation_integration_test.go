package current

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRefreshIsolatesPanicTimeoutAndWalletWriteFailure(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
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
	if _, err := db.Exec(ctx, "INSERT INTO bifrost.accounts(id,external_account_id,alias,enabled_from) VALUES($1,$2,'isolation test',now()-interval '1 minute')", account, "isolation-"+account); err != nil {
		t.Fatal(err)
	}
	var recoverCheck atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	svc := NewService(ctx, db, func(ctx context.Context, _, wallet string, _ *collection.PriceBook) (collection.Result, error) {
		switch wallet {
		case "spot":
			if !recoverCheck.Load() {
				panic("synthetic secret that must not be persisted")
			}
			close(entered)
			<-release
		case "funding":
			<-ctx.Done()
		}
		r := collection.Result{ObservedAt: BatchTime(ctx), Complete: true}
		if wallet == "earn" {
			// 错误归属会使该钱包的事务回滚。
			r.Items = []holdings.Item{{Wallet: "spot"}}
		}
		return r, nil
	})
	svc.Validate = func(context.Context, string) error { return nil }
	svc.LoadPrices = func(context.Context, bool) (*collection.PriceBook, error) {
		panic("synthetic price loader failure")
	}
	timeouts := holdingrequest.DefaultTimeouts()
	timeouts.Wallet = 500 * time.Millisecond
	svc.SetExecutor(holdingrequest.NewExecutor(timeouts, nil, 4, int(db.Config().MaxConns)))
	wait := func(batch string) map[string]Task {
		t.Helper()
		for ctx.Err() == nil {
			tasks, err := svc.Status(ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			complete := len(tasks) > 0
			wallets := make(map[string]Task, len(tasks))
			for _, task := range tasks {
				wallets[task.Wallet] = task
				complete = complete && task.State != "running"
			}
			if complete {
				return wallets
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("wallet results did not settle")
		return nil
	}
	started, err := svc.Refresh(ctx, []string{account}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks := wait(started[0].Batch)
	for wallet, reason := range map[string]string{
		"spot": "采集执行异常", "funding": "交易所请求超时", "earn": "结果保存失败",
	} {
		got := tasks[wallet]
		if got.State != "failed" || got.Reason == nil || *got.Reason != reason || got.Last != nil {
			t.Fatalf("%s = %+v, expected %s", wallet, got, reason)
		}
	}
	if got := tasks["usdm"]; got.State != "succeeded" {
		t.Fatalf("sibling did not succeed: %+v", got)
	}
	started, err = svc.Refresh(ctx, []string{account}, []string{"usdm"})
	if err != nil {
		t.Fatal(err)
	}
	if got := wait(started[0].Batch)["usdm"]; got.State != "succeeded" {
		t.Fatalf("next round did not succeed: %+v", got)
	}

	recoverCheck.Store(true)
	old, err := svc.Refresh(ctx, []string{account}, []string{"spot"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := svc.Recover(ctx); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	recoverCheck.Store(false)
	for {
		restarted, err := svc.Refresh(ctx, []string{account}, []string{"spot"})
		if err != nil {
			t.Fatal(err)
		}
		if restarted[0].Batch != old[0].Batch {
			wait(restarted[0].Batch)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := wait(old[0].Batch)["spot"]; got.State != "interrupted" || got.Last != nil {
		t.Fatalf("late success changed recovered run: %+v", got)
	}
}
