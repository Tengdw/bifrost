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
	rows := Symbols(snapshots, &total, &total, at)
	if len(rows) != 2 || rows[0].Class != "us_equity" || rows[1].Class != "other" ||
		rows[0].Symbol != symbol || rows[1].Symbol != symbol || rows[0].ValueUSD == nil || rows[0].ValueUSD.String() != "200" ||
		rows[1].ValueUSD == nil || rows[1].ValueUSD.String() != "0.000000000493827156" || rows[1].Share == nil || !rows[1].Share.IsPositive() {
		t.Fatalf("unexpected symbol totals: %+v", rows)
	}

	// 一个账号的同币持仓缺价时，该标的完整金额也未知，其他标的仍然可估值。
	snapshots[1].Items[0].Price = nil
	subtotal := stockPrice.Add(price.Mul(decimal.NewFromInt(2)))
	rows = Symbols(snapshots, nil, &subtotal, at)
	if rows[0].ValueUSD == nil || rows[0].Coverage.Quality != "complete" || rows[0].Share != nil ||
		rows[1].ValueUSD != nil || rows[1].Coverage.Quality != "partial" || rows[1].Share != nil ||
		len(rows[1].Coverage.Accounts) != 1 || rows[1].Coverage.Accounts[0] != "A" || len(rows[1].Coverage.Reasons) != 1 ||
		rows[1].PricedSubtotalUSD == nil || rows[1].PricedSubtotalUSD.String() != "0.000000000246913578" || rows[1].PricedShare == nil {
		t.Fatalf("unexpected partial symbol totals: %+v", rows)
	}

	snapshots[1].Wallets = []string{"spot"}
	rows = Symbols(snapshots, nil, &subtotal, at)
	for _, row := range rows {
		if row.ValueUSD != nil || row.Share != nil || row.Coverage.Quality != "partial" {
			t.Fatalf("missing wallets may contain a holding: %+v", row)
		}
	}
}

func TestSymbolsKeepPricedPortionsAcrossAccountsAndWallets(t *testing.T) {
	one := decimal.NewFromInt(1)
	item := func(wallet, asset string, quantity int64, price *decimal.Decimal) Item {
		return Item{Wallet: wallet, Asset: asset, Class: "other", Quantity: decimal.NewFromInt(quantity), Price: price}
	}
	snapshots := []Snapshot{
		{Account: "A", Wallets: WalletNames, Items: []Item{
			item("spot", "BTC", 70, &one), item("earn", "BTC", 10, &one), item("spot", "ETH", 25, &one),
		}},
		{Account: "B", Wallets: WalletNames, Items: []Item{
			item("funding", "BTC", 20, &one), item("spot", "BTC", 1, nil),
			item("spot", "UNKNOWN", 1, nil), item("spot", "ZERO", 0, nil),
		}},
		{Account: "C", ExpectedScopes: []string{}},
	}
	subtotal := decimal.NewFromInt(125)
	rows := Symbols(snapshots, nil, &subtotal, time.Time{})
	if len(rows) != 4 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	want := []struct{ symbol, subtotal, share string }{
		{"BTC", "100", "0.8"}, {"ETH", "25", "0.2"}, {"ZERO", "0", "0"}, {"UNKNOWN", "", ""},
	}
	decimalString := func(n *decimal.Decimal) string {
		if n == nil {
			return ""
		}
		return n.String()
	}
	for i, row := range rows {
		if row.Symbol != want[i].symbol || row.ValueUSD != nil || row.Share != nil || row.Coverage.Quality != "partial" ||
			decimalString(row.PricedSubtotalUSD) != want[i].subtotal || decimalString(row.PricedShare) != want[i].share {
			t.Fatalf("row %d = %+v, want %+v", i, row, want[i])
		}
	}
	if len(rows[0].Coverage.Accounts) != 1 || rows[0].Coverage.Accounts[0] != "A" || len(rows[0].Coverage.Reasons) != 2 {
		t.Fatalf("BTC coverage lost a gap: %+v", rows[0].Coverage)
	}
}

func TestSymbolsOmitSharesWhenAnItemIsNegative(t *testing.T) {
	positive, negative, total := decimal.NewFromInt(100), decimal.NewFromInt(-10), decimal.NewFromInt(90)
	rows := Symbols([]Snapshot{{Wallets: WalletNames, Items: []Item{
		{Asset: "X", Quantity: decimal.NewFromInt(1), Price: &positive},
		{Asset: "Y", Quantity: decimal.NewFromInt(1), Price: &negative},
	}}}, &total, &total, time.Time{})
	if len(rows) != 2 || rows[0].Share != nil || rows[1].Share != nil || rows[0].PricedShare != nil || rows[1].PricedShare != nil {
		t.Fatalf("negative holding has misleading allocation: %+v", rows)
	}
}

func TestSymbolsKeepExactAmountsWhenSharesRoundToOnePercent(t *testing.T) {
	below := decimal.RequireFromString("9.999999999999999999")
	total := decimal.NewFromInt(1000)
	rest := total.Sub(below)
	rows := Symbols([]Snapshot{{Wallets: WalletNames, Items: []Item{
		{Asset: "REST", Quantity: decimal.NewFromInt(1), Price: &rest},
		{Asset: "BELOW", Quantity: decimal.NewFromInt(1), Price: &below},
	}}}, &total, &total, time.Time{})
	if len(rows) != 2 || rows[1].Symbol != "BELOW" || rows[1].PricedSubtotalUSD == nil ||
		!rows[1].PricedSubtotalUSD.Equal(below) || rows[1].PricedShare == nil || rows[1].PricedShare.String() != "0.01" {
		t.Fatalf("expected an exact amount below the threshold with a rounded 1%% share: %+v", rows)
	}
}
