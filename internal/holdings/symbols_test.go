package holdings

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestSymbolsSeparateAssetClassesAndKeepDecimalPrecision(t *testing.T) {
	at := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	price := decimal.RequireFromString("0.000000000123456789")
	stockPrice := decimal.NewFromInt(200)
	symbol := "X"
	coin := Item{Wallet: "spot", Asset: "X", Class: "other", Quantity: decimal.NewFromInt(2), Price: &price}
	stock := Item{Wallet: "funding", Asset: "EQ_X", Symbol: &symbol, Class: "us_equity", Quantity: decimal.NewFromInt(1), Price: &stockPrice}
	snapshots := []Snapshot{
		{Account: "A", At: at, Wallets: WalletNames, Items: []Item{coin, stock}},
		{Account: "B", At: at, Wallets: WalletNames, Items: []Item{coin}},
	}
	total := stockPrice.Add(price.Mul(decimal.NewFromInt(4)))
	rows := Symbols(snapshots, &total, at)
	if len(rows) != 2 || rows[0].Class != "us_equity" || rows[1].Class != "other" ||
		rows[0].Symbol != symbol || rows[1].Symbol != symbol || rows[0].ValueUSD == nil || rows[0].ValueUSD.String() != "200" ||
		rows[1].ValueUSD == nil || rows[1].ValueUSD.String() != "0.000000000493827156" || rows[1].Share == nil || !rows[1].Share.IsPositive() {
		t.Fatalf("unexpected symbol totals: %+v", rows)
	}

	// 一个账号的同币持仓缺价时，该标的完整金额也未知，其他标的仍然可估值。
	snapshots[1].Items[0].Price = nil
	rows = Symbols(snapshots, nil, at)
	if rows[0].ValueUSD == nil || rows[0].Coverage.Quality != "complete" || rows[0].Share != nil ||
		rows[1].ValueUSD != nil || rows[1].Coverage.Quality != "partial" || rows[1].Share != nil ||
		len(rows[1].Coverage.Accounts) != 1 || rows[1].Coverage.Accounts[0] != "A" || len(rows[1].Coverage.Reasons) != 1 {
		t.Fatalf("unexpected partial symbol totals: %+v", rows)
	}

	snapshots[1].Wallets = []string{"spot"}
	rows = Symbols(snapshots, nil, at)
	for _, row := range rows {
		if row.ValueUSD != nil || row.Share != nil || row.Coverage.Quality != "partial" {
			t.Fatalf("missing wallets may contain a holding: %+v", row)
		}
	}
}

func TestSymbolsOmitSharesWhenAnItemIsNegative(t *testing.T) {
	positive, negative, total := decimal.NewFromInt(100), decimal.NewFromInt(-10), decimal.NewFromInt(90)
	rows := Symbols([]Snapshot{{Wallets: WalletNames, Items: []Item{
		{Asset: "X", Quantity: decimal.NewFromInt(1), Price: &positive},
		{Asset: "Y", Quantity: decimal.NewFromInt(1), Price: &negative},
	}}}, &total, time.Time{})
	if len(rows) != 2 || rows[0].Share != nil || rows[1].Share != nil {
		t.Fatalf("negative holding has misleading allocation: %+v", rows)
	}
}
