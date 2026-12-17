package quantity_test

import (
	"testing"
	"time"

	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func TestHistoricalConfirmationPreservesLaterWallet(t *testing.T) {
	ctx, pool, store, scope := openStore(t)
	btc := quantity.Identity{Key: "BTC", Asset: "BTC"}
	eth := quantity.Identity{Key: "ETH", Asset: "ETH"}
	older := complete("11111111-0000-4000-8000-000000000001", testDate)
	older.Holdings = []quantity.Holding{{Identity: btc, Quantity: decimal.NewFromInt(2)}}
	later := complete("11111111-0000-4000-8000-000000000002", testDate.Add(time.Hour))
	later.Holdings = []quantity.Holding{{Identity: eth, Quantity: decimal.NewFromInt(3)}}
	if err := store.Record(ctx, scope, later); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return quantity.RecordHistorical(ctx, tx, scope, older)
		}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := store.At(ctx, scope, testDate)
	if err != nil || before.Confirmed == nil || len(before.Confirmed.Versions) != 1 ||
		before.Confirmed.Versions[0].Identity != btc || before.Confirmed.Versions[0].Quantity.String() != "2" {
		t.Fatalf("historic wallet = %+v, %v", before.Confirmed, err)
	}
	after, err := store.At(ctx, scope, later.TargetAt)
	if err != nil || after.Confirmed == nil || len(after.Confirmed.Versions) != 2 ||
		after.Confirmed.Versions[0].Present || after.Confirmed.Versions[0].ObservationID != later.ID ||
		!after.Confirmed.Versions[1].Present || after.Confirmed.Versions[1].Quantity.String() != "3" {
		t.Fatalf("later wallet = %+v, %v", after.Confirmed, err)
	}
}
