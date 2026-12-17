package current

import (
	"context"
	"os"
	"strings"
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
