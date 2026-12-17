package current

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestLegacyRefreshAppliesBalanceCutoffToEachOKXPriceLeg(t *testing.T) {
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	for _, tc := range []struct {
		name                 string
		futureBook, futureFX bool
		wantState            string
	}{
		{name: "future book", futureBook: true, wantState: "partial"},
		{name: "future FX", futureFX: true, wantState: "partial"},
		{name: "within cutoff", wantState: "succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			pool, err := pgxpool.New(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); pool.Close() }()
			if err := migrations.Apply(ctx, pool); err != nil {
				t.Fatal(err)
			}
			account := uuid()
			if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
				VALUES($1,'okx',$2,'synthetic legacy price',now()-interval '1 minute')`, account, account); err != nil {
				t.Fatal(err)
			}
			asset := "SYNTH-" + account
			balanceAt := make(chan time.Time, 1)
			service := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
				at := time.Now().UTC()
				balanceAt <- at
				return collection.Result{ObservedAt: at, Complete: true, Items: []holdings.Item{{
					Wallet: "funding", Key: asset, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(1),
				}}}, nil
			})
			service.Validate = func(context.Context, string) error { return nil }
			service.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
				return AccountMetadata{Provider: "okx", Scopes: []string{"funding"}}, nil
			}
			service.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
				select {
				case at := <-balanceAt:
					bookAt, fxAt := at, at.Add(-time.Second)
					if tc.futureBook {
						bookAt = time.Now().UTC()
					}
					if tc.futureFX {
						fxAt = time.Now().UTC()
					}
					fx := collection.Quote{Price: decimal.NewFromInt(1), Source: "Binance.com Spot fixture", Path: "USDT/USD", PricedAt: fxAt, ReceivedAt: fxAt}
					quote := collection.Quote{Price: decimal.NewFromInt(110), Source: "OKX Spot book midpoint", Path: asset + "/USDT", PricedAt: bookAt, ReceivedAt: bookAt}
					return collection.FreezeStablePrices(nil, nil, &fx, nil).WithOKXUSDT(map[string]collection.Quote{asset: quote}), nil
				case <-ctx.Done():
					return nil, nil
				}
			}
			service.EnableIndependentSnapshots(nil)
			tasks, err := service.Refresh(ctx, []string{account}, []string{"funding"})
			if err != nil || len(tasks) != 1 {
				t.Fatalf("refresh: %v %v", tasks, err)
			}
			batchID := tasks[0].Batch
			var batch Batch
			eventually(t, ctx, "legacy batch did not settle", func() bool {
				batch, err = service.Load(ctx, batchID, []string{account})
				return err == nil
			})
			if len(batch.Runs) != 1 || len(batch.Runs[0].Result.Items) != 1 {
				t.Fatalf("legacy read: %+v", batch.Runs)
			}
			run := batch.Runs[0]
			value := run.Result.Items[0].Value()
			if run.State != tc.wantState {
				t.Fatalf("legacy state = %s, value = %v, want %s", run.State, value, tc.wantState)
			}
			if tc.wantState == "partial" {
				if value != nil || !strings.Contains(run.Reason, "缺少合格 USD 报价") {
					t.Fatalf("legacy valuation should report missing price: %+v", run)
				}
			} else if value == nil || value.String() != "110" {
				t.Fatalf("eligible legacy value = %v, want 110", value)
			}
		})
	}
}

type fixedTargetEquity struct {
	quote collection.Quote
	calls atomic.Int32
}

func (source *fixedTargetEquity) LiveQuote(_ context.Context, _ string, _ time.Time) (collection.Quote, bool, error) {
	return collection.Quote{}, false, nil
}

func (source *fixedTargetEquity) LiveQuoteAt(_ context.Context, _ string, target, _ time.Time) (collection.Quote, bool, error) {
	source.calls.Add(1)
	q := source.quote
	q.SelectedAt, q.ReceivedAt = target, time.Now().UTC()
	return q, true, nil
}

func TestRefreshReusesFrozenEquityAfterServiceRestart(t *testing.T) {
	_, pool := independentHistoryFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	target := time.Date(2026, 5, 5, 19, 45, 0, 0, time.UTC)
	account := historyAccount(t, pool, target.Add(-time.Hour))
	item := holdings.Item{Wallet: "funding", Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity",
		InstrumentID: "synthetic-restart-" + account, Quantity: decimal.NewFromInt(2)}
	newService := func() (*Service, *fixedTargetEquity) {
		source := &fixedTargetEquity{quote: collection.Quote{
			Price: decimal.NewFromInt(103), Source: "synthetic regular minute", Path: "MU/USD",
			PricedAt: target, ValidBefore: target.Add(15 * time.Minute),
			TradingDay: "2026-05-05", MarketOpen: true, SourceSession: collection.EquityRegular,
		}}
		svc := NewService(ctx, pool, func(context.Context, string, string, *collection.PriceBook) (collection.Result, error) {
			return collection.Result{ObservedAt: time.Now().UTC(), Complete: true, Items: []holdings.Item{item}}, nil
		})
		svc.now = func() time.Time { return target.Add(6 * time.Minute) }
		svc.Validate = func(context.Context, string) error { return nil }
		svc.LookupAccount = func(context.Context, string) (AccountMetadata, error) {
			return AccountMetadata{Provider: "binance", Scopes: []string{"funding"}}, nil
		}
		svc.EnableIndependentSnapshots(source)
		return svc, source
	}
	refresh := func(svc *Service) {
		t.Helper()
		tasks, err := svc.Refresh(ctx, []string{account}, []string{"funding"})
		if err != nil || len(tasks) != 1 {
			t.Fatalf("refresh: %v %v", tasks, err)
		}
		id := tasks[0].Batch
		eventually(t, ctx, "equity batch did not settle", func() bool {
			b, err := svc.Load(ctx, id, []string{account})
			return err == nil && len(b.Runs) == 1 && (b.Runs[0].State == "succeeded" || b.Runs[0].State == "partial")
		})
		w := historyRequest(t, svc, "/api/v1/holdings?batchId="+id+"&accountIds="+account)
		assertHistoryJSON(t, w, `"valueUsd":"206"`, `"quality":"complete"`)
	}
	original, source := newService()
	refresh(original)
	refresh(original)
	if calls := source.calls.Load(); calls != 1 {
		t.Fatalf("in-memory same-round refresh made %d requests, want 1", calls)
	}
	restarted, reopenedSource := newService()
	refresh(restarted)
	if calls := reopenedSource.calls.Load(); calls != 0 {
		t.Fatalf("restarted refresh made %d requests for a completed round", calls)
	}
}
