package holdings

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type SymbolValue struct {
	Symbol   string           `json:"symbol"`
	Class    string           `json:"assetClass"`
	ValueUSD *decimal.Decimal `json:"valueUsd"`
	Share    *decimal.Decimal `json:"share"`
	Coverage Coverage         `json:"coverage"`
}

// Symbols 按标的汇总同一批持仓。未观察的钱包可能还有该标的，故完整金额未知。
func Symbols(snapshots []Snapshot, total *decimal.Decimal, asOf time.Time) []SymbolValue {
	type assetIdentity struct {
		class, symbol string
	}
	type symbolTotal struct {
		value   decimal.Decimal
		missing map[string][]string
	}
	totals := make(map[assetIdentity]*symbolTotal)
	missingWallets := make(map[string][]string)
	canShare := total != nil && total.IsPositive()
	for _, snapshot := range snapshots {
		missingWallets[snapshot.Account] = snapshot.missingWallets("")
		for _, item := range snapshot.Items {
			symbol := item.Asset
			if item.Class == "us_equity" {
				symbol = strings.TrimPrefix(symbol, "EQ_")
				if item.Symbol != nil && *item.Symbol != "" {
					symbol = *item.Symbol
				}
			}
			identity := assetIdentity{class: item.Class, symbol: symbol}
			if totals[identity] == nil {
				totals[identity] = &symbolTotal{value: decimal.Zero, missing: make(map[string][]string)}
			}
			sum := totals[identity]
			if value := item.Value(); value != nil {
				sum.value = sum.value.Add(*value)
				canShare = canShare && !value.IsNegative()
			} else {
				sum.missing[snapshot.Account] = append(sum.missing[snapshot.Account], item.MissingReason())
			}
		}
	}
	result := make([]SymbolValue, 0, len(totals))
	for identity, sum := range totals {
		coverage := Coverage{Quality: "complete", AsOf: asOf, Reasons: []string{}, Accounts: []string{}}
		for _, snapshot := range snapshots {
			wallets, prices := missingWallets[snapshot.Account], sum.missing[snapshot.Account]
			if len(wallets) == 0 && len(prices) == 0 {
				coverage.Accounts = append(coverage.Accounts, snapshot.Account)
				continue
			}
			coverage.Quality = "partial"
			coverage.Reasons = append(coverage.Reasons, wallets...)
			coverage.Reasons = append(coverage.Reasons, prices...)
		}
		row := SymbolValue{Symbol: identity.symbol, Class: identity.class, Coverage: coverage}
		if coverage.Quality == "complete" {
			row.ValueUSD = &sum.value
			if canShare {
				share := sum.value.Div(*total)
				row.Share = &share
			}
		}
		result = append(result, row)
	}
	slices.SortFunc(result, func(a, b SymbolValue) int {
		switch {
		case a.ValueUSD == nil && b.ValueUSD != nil:
			return 1
		case a.ValueUSD != nil && b.ValueUSD == nil:
			return -1
		case a.ValueUSD != nil && b.ValueUSD != nil:
			if order := b.ValueUSD.Cmp(*a.ValueUSD); order != 0 {
				return order
			}
		}
		if order := cmp.Compare(a.Symbol, b.Symbol); order != 0 {
			return order
		}
		return cmp.Compare(a.Class, b.Class)
	})
	return result
}
