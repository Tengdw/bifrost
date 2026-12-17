package holdings

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// Snapshot 仅包含同一账号、同一批次的已观察钱包。
type Snapshot struct {
	ID, Account, Provider string
	At                    time.Time
	Wallets               []string
	// nil 表示旧版的固定币安钱包范围，空列表表示该账号在批次中的范围未知。
	ExpectedScopes      []string
	OutsideBatch        bool
	PartialScopeReasons map[string]string
	Items               []Item
}
type Item struct {
	Wallet, Key, Asset, Class string
	Symbol                    *string
	ValuationBlockedReason    string `json:"-"`
	QuantityUnknown           bool   `json:"-"`
	Quantity                  decimal.Decimal
	Price                     *decimal.Decimal
	AssetKind                 string
	InstrumentID              string
	Market                    string
	QuantityUnit              string
	QuoteCurrency             string
	LocalPrice                *decimal.Decimal
	USDExchangeRate           *decimal.Decimal
	FXSource                  string
	FXPricedAt                *time.Time
}

const ExampleAccount = "00000000-0000-4000-8000-000000000001"

var WalletNames = []string{"spot", "funding", "earn", "usdm"}

func Example(stockPrice *decimal.Decimal) Snapshot {
	id := "00000000-0000-4000-8000-000000000010"
	minute := 0
	if stockPrice == nil {
		id = "00000000-0000-4000-8000-000000000011"
		minute = 15
	}
	symbol := "MU"
	one := decimal.NewFromInt(1)
	return Snapshot{ID: id, Account: ExampleAccount, At: time.Date(2026, 1, 2, 2, minute, 0, 0, time.UTC), Wallets: append([]string(nil), WalletNames...), Items: []Item{
		{Wallet: "funding", Key: "USD", Asset: "USD", Class: "other", Quantity: decimal.NewFromInt(800), Price: &one},
		{Wallet: "funding", Key: "EQ_MU", Asset: "EQ_MU", Class: "us_equity", Symbol: &symbol, Quantity: decimal.NewFromInt(2), Price: stockPrice}}}
}

type Coverage struct {
	Quality  string    `json:"quality"`
	Reasons  []string  `json:"reasons"`
	AsOf     time.Time `json:"asOf"`
	Accounts []string  `json:"comparableAccountIds"`
}
type Group struct {
	Wallet   string           `json:"wallet,omitempty"`
	Class    string           `json:"assetClass,omitempty"`
	ValueUSD *decimal.Decimal `json:"valueUsd"`
	Subtotal *decimal.Decimal `json:"pricedSubtotalUsd"`
	Share    *decimal.Decimal `json:"share"`
	Coverage Coverage         `json:"coverage"`
}
type AccountRow struct {
	Account  string           `json:"accountId"`
	Total    *decimal.Decimal `json:"totalUsd"`
	Wallets  []Group          `json:"wallets"`
	Provider string           `json:"provider,omitempty"`
}
type Overview struct {
	Batch    string           `json:"batchId"`
	Currency string           `json:"currency"`
	At       time.Time        `json:"asOf"`
	TotalUSD *decimal.Decimal `json:"totalUsd"`
	Subtotal *decimal.Decimal `json:"pricedSubtotalUsd"`
	Coverage Coverage         `json:"coverage"`
	Wallets  []Group          `json:"allocation"`
	Classes  []Group          `json:"assetClassAllocation"`
	Accounts []AccountRow     `json:"accountRows"`
}

type LatestOverview struct {
	Overview
	ObservedAt *time.Time    `json:"observedAt"`
	Symbols    []SymbolValue `json:"symbols"`
}

func (s Snapshot) coverage() Coverage {
	return Coverage{"complete", []string{}, s.At, []string{s.Account}}
}
func (i Item) Value() *decimal.Decimal {
	if i.QuantityUnknown {
		return nil
	}
	if i.Quantity.IsZero() {
		v := decimal.Zero
		return &v
	}
	if i.Price == nil {
		return nil
	}
	v := i.Quantity.Mul(*i.Price)
	return &v
}

func (i Item) USDPrice() *decimal.Decimal {
	if i.LocalPrice == nil {
		return i.Price
	}
	if i.QuoteCurrency == "USD" {
		return i.LocalPrice
	}
	if i.QuoteCurrency == "" || i.USDExchangeRate == nil || !i.USDExchangeRate.IsPositive() {
		return nil
	}
	price := i.LocalPrice.Mul(*i.USDExchangeRate)
	return &price
}

func (s Snapshot) Scopes() []string {
	if s.ExpectedScopes == nil {
		return WalletNames
	}
	return s.ExpectedScopes
}

func (s Snapshot) missingWallets(wallet string) []string {
	var reasons []string
	if s.OutsideBatch {
		return []string{s.Account + " 本批未采集"}
	}
	if len(s.Scopes()) == 0 {
		return []string{"该批次未覆盖此账号"}
	}
	for _, w := range s.Scopes() {
		if (wallet == "" || wallet == w) && !slices.Contains(s.Wallets, w) {
			reason := s.PartialScopeReasons[w]
			if reason == "" {
				reason = w + " 未观察"
			}
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

func (s Snapshot) group(wallet, class string) Group {
	sum := decimal.Zero
	priced := false
	g := Group{Wallet: wallet, Class: class, Coverage: s.coverage()}
	if missing := s.missingWallets(wallet); len(missing) > 0 {
		g.Coverage.Quality = "partial"
		g.Coverage.Reasons = append(g.Coverage.Reasons, missing...)
	}
	for _, i := range s.Items {
		if (wallet != "" && i.Wallet != wallet) || (class != "" && i.Class != class) {
			continue
		}
		if v := i.Value(); v != nil {
			sum = sum.Add(*v)
			priced = true
		} else {
			g.Coverage.Quality = "partial"
			reason := i.MissingReason()
			// 总览从钱包采集记录附上完整核对原因，分组则单独报告一次。
			if i.ValuationBlockedReason == "" || ((wallet != "" || class != "") && !slices.Contains(g.Coverage.Reasons, reason)) {
				g.Coverage.Reasons = append(g.Coverage.Reasons, reason)
			}
		}
	}
	if g.Coverage.Quality == "complete" {
		g.ValueUSD = &sum
	}
	if priced || g.ValueUSD != nil {
		g.Subtotal = &sum
	}
	return g
}
func AssetClasses(snapshots []Snapshot) []string {
	classes := []string{"us_equity", "other"}
	for _, snapshot := range snapshots {
		for _, item := range snapshot.Items {
			if !slices.Contains(classes, item.Class) {
				classes = append(classes, item.Class)
			}
		}
	}
	return classes
}

func Summarize(s Snapshot) Overview {
	return SummarizeClasses(s, AssetClasses([]Snapshot{s}))
}

func SummarizeClasses(s Snapshot, classes []string) Overview {
	all := s.group("", "")
	result := Overview{Batch: s.ID, Currency: "USD", At: s.At, TotalUSD: all.ValueUSD, Subtotal: all.Subtotal, Coverage: all.Coverage,
		Wallets: make([]Group, 0, len(s.Scopes())), Classes: make([]Group, 0, len(classes))}
	for _, w := range s.Scopes() {
		result.Wallets = append(result.Wallets, s.group(w, ""))
	}
	for _, c := range classes {
		result.Classes = append(result.Classes, s.group("", c))
	}
	for _, groups := range [][]Group{result.Wallets, result.Classes} {
		for j := range groups {
			if result.TotalUSD != nil && result.TotalUSD.IsPositive() && groups[j].ValueUSD != nil {
				share := groups[j].ValueUSD.Div(*result.TotalUSD)
				groups[j].Share = &share
			}
		}
	}
	result.Accounts = []AccountRow{{Account: s.Account, Total: result.TotalUSD, Wallets: result.Wallets, Provider: s.Provider}}
	return result
}

func (i Item) MissingReason() string {
	if i.ValuationBlockedReason != "" {
		return i.ValuationBlockedReason
	}
	unit := " 单位"
	if i.Class == "us_equity" || i.QuantityUnit == "share" || i.QuantityUnit == "shares" {
		unit = " 股"
	}
	return i.Asset + " " + i.Quantity.String() + unit + "缺价"
}
