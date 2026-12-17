package holdings

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type SymbolValue struct {
	Symbol            string           `json:"symbol"`
	Class             string           `json:"assetClass"`
	Identity          string           `json:"identity"`
	Market            string           `json:"market,omitempty"`
	InstrumentID      string           `json:"instrumentId,omitempty"`
	ValueUSD          *decimal.Decimal `json:"valueUsd"`
	Share             *decimal.Decimal `json:"share"`
	PricedSubtotalUSD *decimal.Decimal `json:"pricedSubtotalUsd"`
	PricedShare       *decimal.Decimal `json:"pricedShare"`
	Coverage          Coverage         `json:"coverage"`
}

// DisplaySymbol returns the explicit symbol or the asset code used for display.
func (i Item) DisplaySymbol() string {
	if i.Symbol != nil && *i.Symbol != "" {
		return *i.Symbol
	}
	if i.Class == "us_equity" {
		return strings.TrimPrefix(i.Asset, "EQ_")
	}
	return i.Asset
}

// InstrumentKey identifies a holding across wallets and accounts.
func (i Item) InstrumentKey(provider string) string {
	if i.InstrumentID != "" {
		return "instrument:" + i.InstrumentID
	}
	switch {
	case i.AssetKind == "cash" || (i.AssetKind == "" && i.Class == "other" && i.Asset == "USD"):
		return "cash:" + i.Asset
	case i.AssetKind == "crypto" || (i.AssetKind == "" && i.Class == "other" && i.Market == ""):
		return "crypto:" + i.Asset
	case i.AssetKind == "" && i.Class == "us_equity" && i.Market == "":
		return "legacy:us_equity:" + i.DisplaySymbol()
	default:
		return "asset:" + url.QueryEscape(provider) + ":" + url.QueryEscape(i.Market) + ":" + url.QueryEscape(i.Asset)
	}
}

// Symbols 按标的汇总同一批持仓，分别保留完整金额与已估值小计。
func Symbols(snapshots []Snapshot, total, pricedSubtotal *decimal.Decimal, asOf time.Time) []SymbolValue {
	type symbolTotal struct {
		value   decimal.Decimal
		priced  bool
		missing map[string][]string
		row     SymbolValue
	}
	totals := make(map[string]*symbolTotal)
	missingWallets := make(map[string][]string)
	nonnegative := true
	for _, snapshot := range snapshots {
		missingWallets[snapshot.Account] = snapshot.missingWallets("")
		for _, item := range snapshot.Items {
			identity := item.InstrumentKey(snapshot.Provider)
			if totals[identity] == nil {
				totals[identity] = &symbolTotal{
					value: decimal.Zero, missing: make(map[string][]string),
					row: SymbolValue{Symbol: item.DisplaySymbol(), Class: item.Class, Identity: identity, Market: item.Market, InstrumentID: item.InstrumentID},
				}
			}
			sum := totals[identity]
			if sum.row.Market != item.Market {
				sum.row.Market = ""
			}
			if value := item.Value(); value != nil {
				sum.value = sum.value.Add(*value)
				sum.priced = true
				nonnegative = nonnegative && !value.IsNegative()
			} else {
				sum.missing[snapshot.Account] = append(sum.missing[snapshot.Account], item.MissingReason())
			}
		}
	}
	canShare := nonnegative && total != nil && total.IsPositive()
	canPriceShare := nonnegative && pricedSubtotal != nil && pricedSubtotal.IsPositive()
	result := make([]SymbolValue, 0, len(totals))
	for _, sum := range totals {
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
		row := sum.row
		row.Coverage = coverage
		if sum.priced {
			row.PricedSubtotalUSD = &sum.value
			if canPriceShare {
				share := sum.value.Div(*pricedSubtotal)
				row.PricedShare = &share
			}
		}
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
		case a.PricedSubtotalUSD == nil && b.PricedSubtotalUSD != nil:
			return 1
		case a.PricedSubtotalUSD != nil && b.PricedSubtotalUSD == nil:
			return -1
		case a.PricedSubtotalUSD != nil && b.PricedSubtotalUSD != nil:
			if order := b.PricedSubtotalUSD.Cmp(*a.PricedSubtotalUSD); order != 0 {
				return order
			}
		}
		if order := cmp.Compare(a.Symbol, b.Symbol); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Class, b.Class); order != 0 {
			return order
		}
		return cmp.Compare(a.Identity, b.Identity)
	})
	return result
}
