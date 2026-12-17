package valuation

import (
	"slices"
	"strings"

	"github.com/shopspring/decimal"
)

// Allocation shares use the known portfolio amount even when coverage is partial.
type Allocation struct {
	Totals
	Key          string           `json:"key"`
	Symbol       string           `json:"symbol,omitempty"`
	Class        string           `json:"assetClass,omitempty"`
	Market       string           `json:"market,omitempty"`
	InstrumentID string           `json:"instrumentId,omitempty"`
	Share        *decimal.Decimal `json:"share"`
}

type Distribution struct {
	Accounts []Allocation `json:"accounts"`
	Wallets  []Allocation `json:"wallets"`
	Classes  []Allocation `json:"classes"`
	Symbols  []Allocation `json:"symbols"`
}

type allocationTotal struct {
	row Allocation
	total
}

func allocationFor(groups map[string]*allocationTotal, key string) *allocationTotal {
	if groups[key] == nil {
		groups[key] = &allocationTotal{row: Allocation{Key: key}}
	}
	return groups[key]
}

func (r Result) distribution() Distribution {
	accounts := make(map[string]*allocationTotal)
	wallets := make(map[string]*allocationTotal)
	classes := make(map[string]*allocationTotal)
	symbols := make(map[string]*allocationTotal)
	unknownWallet, carriedWallet, negative := false, false, false
	for _, account := range r.Accounts {
		allocationFor(accounts, account.AccountID).addGroup(account.Totals)
		for _, wallet := range account.Wallets {
			allocationFor(wallets, wallet.Wallet).addGroup(wallet.Totals)
			unknownWallet = unknownWallet || wallet.QuantitySource.State == Unknown
			carriedWallet = carriedWallet || wallet.QuantitySource.State == Carried
			for _, holding := range wallet.Holdings {
				if !holding.Present && holding.ValueUSD != nil {
					continue
				}
				negative = negative || (holding.ValueUSD != nil && holding.ValueUSD.IsNegative())
				estimated := holding.estimated(r.TargetAt)
				allocationFor(classes, holding.Class).add(holding.ValueUSD, estimated)
				symbol := allocationFor(symbols, holding.InstrumentKey)
				if symbol.row.Symbol == "" {
					symbol.row.Symbol = strings.TrimPrefix(holding.Asset, "EQ_")
					if holding.Symbol != nil && *holding.Symbol != "" {
						symbol.row.Symbol = *holding.Symbol
					}
					symbol.row.Class, symbol.row.Market, symbol.row.InstrumentID = holding.Class, holding.Market, holding.InstrumentID
				} else if symbol.row.Market != holding.Market {
					symbol.row.Market = ""
				}
				symbol.add(holding.ValueUSD, estimated)
			}
		}
	}
	for _, class := range []string{"us_equity", "other"} {
		group := allocationFor(classes, class)
		if !group.known && !group.missing && !unknownWallet && len(r.Accounts) != 0 {
			group.add(&decimal.Zero, carriedWallet)
		}
	}
	denominator := r.SubtotalUSD
	if negative {
		denominator = nil
	}
	return Distribution{
		Accounts: allocations(accounts, denominator, false),
		Wallets:  allocations(wallets, denominator, false),
		Classes:  allocations(classes, denominator, unknownWallet),
		Symbols:  allocations(symbols, denominator, unknownWallet),
	}
}

func allocations(groups map[string]*allocationTotal, denominator *decimal.Decimal, missing bool) []Allocation {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	rows := make([]Allocation, 0, len(keys))
	for _, key := range keys {
		group := groups[key]
		group.missing = group.missing || missing
		row := group.row
		row.Totals = group.result()
		if row.SubtotalUSD != nil && denominator != nil && denominator.IsPositive() {
			share := row.SubtotalUSD.Div(*denominator)
			row.Share = &share
		}
		rows = append(rows, row)
	}
	return rows
}

type Overview struct {
	Result
	Distribution Distribution `json:"distribution"`
}

func (r Result) Overview() Overview {
	return Overview{Result: r, Distribution: r.distribution()}
}
