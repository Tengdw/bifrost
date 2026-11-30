package current

import (
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

// HealthyAccounts 筛选同批预期范围内权益可完整估值的账号。
func (b Batch) HealthyAccounts() (healthy, excluded []string) {
	observations := make(map[[2]string]time.Time, len(b.Runs))
	for _, run := range b.Runs {
		if usableQuantity(run.State, run.Reason, run.Result) && !slices.ContainsFunc(run.Result.Items, func(item holdings.Item) bool {
			return item.Value() == nil
		}) {
			observations[[2]string{run.Account, run.Wallet}] = run.Result.ObservedAt
		}
	}
	for _, account := range b.Accounts {
		scopes := b.Expected.accountMetadata(account).Scopes
		var earliest, latest time.Time
		complete := len(scopes) > 0
		for _, scope := range scopes {
			at, ok := observations[[2]string{account, scope}]
			if !ok {
				complete = false
				break
			}
			if earliest.IsZero() || at.Before(earliest) {
				earliest = at
			}
			if at.After(latest) {
				latest = at
			}
		}
		if complete && latest.Sub(earliest) <= observationWindow {
			healthy = append(healthy, account)
		} else {
			excluded = append(excluded, account)
		}
	}
	return healthy, excluded
}

func add(values []*decimal.Decimal) *decimal.Decimal {
	sum := decimal.Zero
	for _, v := range values {
		if v == nil {
			return nil
		}
		sum = sum.Add(*v)
	}
	return &sum
}
func combine(snapshots []holdings.Snapshot) holdings.Overview {
	o := holdings.Overview{Currency: "USD", Wallets: []holdings.Group{}, Classes: []holdings.Group{}, Accounts: []holdings.AccountRow{}, Coverage: holdings.Coverage{Quality: "complete", Reasons: []string{}, Accounts: []string{}}}
	totals, subtotals := []*decimal.Decimal{}, []*decimal.Decimal{}
	classes := holdings.AssetClasses(snapshots)
	walletIndex := make(map[string]int)
	var unknownScopeGroups []holdings.Group
	for n, s := range snapshots {
		single := holdings.SummarizeClasses(s, classes)
		if len(s.Scopes()) == 0 {
			unknownScopeGroups = append(unknownScopeGroups, holdings.Group{Coverage: single.Coverage})
		}
		if n == 0 {
			o.Batch = s.ID
			o.At = s.At
			o.Coverage.AsOf = s.At
			o.Classes = append([]holdings.Group(nil), single.Classes...)
		} else {
			for j, group := range single.Classes {
				mergeGroup(&o.Classes[j], group)
			}
		}
		for _, group := range single.Wallets {
			if j, ok := walletIndex[group.Wallet]; ok {
				mergeGroup(&o.Wallets[j], group)
			} else {
				walletIndex[group.Wallet] = len(o.Wallets)
				o.Wallets = append(o.Wallets, group)
			}
		}
		totals = append(totals, single.TotalUSD)
		if single.Subtotal != nil {
			subtotals = append(subtotals, single.Subtotal)
		}
		o.Accounts = append(o.Accounts, single.Accounts...)
		o.Coverage.Accounts = append(o.Coverage.Accounts, s.Account)
		o.Coverage.Reasons = append(o.Coverage.Reasons, single.Coverage.Reasons...)
	}
	// 缺少该批次的账号范围时，无法排除该账号也应计入现有钱包分组。
	for i := range o.Wallets {
		for _, missing := range unknownScopeGroups {
			mergeGroup(&o.Wallets[i], missing)
		}
	}
	o.TotalUSD = add(totals)
	if len(subtotals) > 0 {
		o.Subtotal = add(subtotals)
	}
	if o.TotalUSD == nil {
		o.Coverage.Quality = "partial"
	}
	nonnegative := true
	for _, snap := range snapshots {
		for _, item := range snap.Items {
			if v := item.Value(); v != nil && v.IsNegative() {
				nonnegative = false
			}
		}
	}
	if !nonnegative {
		for i := range o.Accounts {
			for j := range o.Accounts[i].Wallets {
				o.Accounts[i].Wallets[j].Share = nil
			}
		}
	}
	for _, groups := range [][]holdings.Group{o.Wallets, o.Classes} {
		for i := range groups {
			groups[i].Share = nil
			if nonnegative && o.TotalUSD != nil && o.TotalUSD.IsPositive() && groups[i].ValueUSD != nil {
				v := groups[i].ValueUSD.Div(*o.TotalUSD)
				groups[i].Share = &v
			}
		}
	}
	return o
}

func mergeGroup(left *holdings.Group, right holdings.Group) {
	left.ValueUSD = add([]*decimal.Decimal{left.ValueUSD, right.ValueUSD})
	if right.Subtotal != nil {
		sum := *right.Subtotal
		if left.Subtotal != nil {
			sum = sum.Add(*left.Subtotal)
		}
		left.Subtotal = &sum
	}
	left.Coverage.Reasons = append(left.Coverage.Reasons, right.Coverage.Reasons...)
	left.Coverage.Accounts = append(left.Coverage.Accounts, right.Coverage.Accounts...)
	if right.Coverage.Quality != "complete" {
		left.Coverage.Quality = "partial"
	}
}
