package current

import (
	"context"
	"fmt"
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

type dashboardDisplay struct {
	TotalUSD             *decimal.Decimal       `json:"totalUsd"`
	PricedSubtotalUSD    *decimal.Decimal       `json:"pricedSubtotalUsd"`
	Coverage             holdings.Coverage      `json:"coverage"`
	Allocation           []holdings.Group       `json:"allocation"`
	AssetClassAllocation []holdings.Group       `json:"assetClassAllocation"`
	Symbols              []holdings.SymbolValue `json:"symbols"`
	AccountRows          []dashboardAccount     `json:"accountRows"`
	CollectionObservedAt *time.Time             `json:"collectionObservedAt"`
}

type dashboardAccount struct {
	holdings.AccountRow
	PricedSubtotalUSD *decimal.Decimal `json:"pricedSubtotalUsd"`
	CurrentStatus     string           `json:"currentStatus"`
	CurrentObservedAt *time.Time       `json:"currentObservedAt"`
	ExpectedWallets   []string         `json:"expectedWallets"`
	ObservedWallets   []string         `json:"observedWallets"`
	Source            string           `json:"source"`
	SourceBatchID     *string          `json:"sourceBatchId"`
	SourceObservedAt  *time.Time       `json:"sourceObservedAt"`
}

func (s *Service) dashboardDisplay(ctx context.Context, anchor Batch) (dashboardDisplay, error) {
	display := dashboardDisplay{AccountRows: make([]dashboardAccount, 0, len(anchor.Accounts))}
	snapshots := make([]holdings.Snapshot, 0, len(anchor.Accounts))
	for _, account := range anchor.Accounts {
		metadata := anchor.accountMetadata(account)
		current, last, observedWallets := anchor.dashboardSnapshot(account)
		accountOverview := holdings.Summarize(current)
		row := dashboardAccount{
			CurrentStatus: "unavailable", Source: "unavailable",
			ExpectedWallets: append([]string{}, metadata.Scopes...), ObservedWallets: observedWallets,
		}
		if !last.IsZero() {
			row.CurrentStatus, row.Source = "partial", "current"
			row.CurrentObservedAt, row.SourceObservedAt, row.SourceBatchID = &last, &last, &anchor.ID
			if display.CollectionObservedAt == nil || last.After(*display.CollectionObservedAt) {
				display.CollectionObservedAt = &last
			}
		}
		if accountOverview.TotalUSD != nil {
			row.CurrentStatus = "complete"
		} else if len(metadata.Scopes) > 0 {
			fallback, err := s.dashboardFallback(ctx, anchor.At, account, metadata)
			if err != nil {
				return dashboardDisplay{}, fmt.Errorf("read complete dashboard snapshot: %w", err)
			}
			if fallback != nil {
				// 原批次可能覆盖更多钱包，展示金额只纳入锚点的范围。
				fallback.Expected[account] = metadata
				snapshot, sourceAt, _ := fallback.dashboardSnapshot(account)
				current = snapshot
				row.Source, row.SourceBatchID, row.SourceObservedAt = "fallback", &fallback.ID, &sourceAt
				accountOverview = holdings.Summarize(current)
			}
		}
		row.PricedSubtotalUSD = accountOverview.Subtotal
		snapshots = append(snapshots, current)
		display.AccountRows = append(display.AccountRows, row)
	}

	overview := combine(snapshots)
	overview.Coverage.AsOf = anchor.At
	for _, groups := range [][]holdings.Group{overview.Wallets, overview.Classes} {
		for i := range groups {
			groups[i].Coverage.AsOf = anchor.At
		}
	}
	if len(snapshots) == 0 {
		overview.TotalUSD = nil
		overview.Coverage.Quality = "unavailable"
	}
	for i, row := range overview.Accounts {
		display.AccountRows[i].AccountRow = row
	}
	display.TotalUSD, display.PricedSubtotalUSD = overview.TotalUSD, overview.Subtotal
	display.Coverage, display.Allocation, display.AssetClassAllocation = overview.Coverage, overview.Wallets, overview.Classes
	display.Symbols = holdings.Symbols(snapshots, overview.TotalUSD, overview.Subtotal, anchor.At)
	return display, nil
}

func (b Batch) dashboardSnapshot(account string) (holdings.Snapshot, time.Time, []string) {
	scopes := b.accountMetadata(account).Scopes
	var first, last time.Time
	runs := make([]Run, 0, len(scopes))
	observations := make(map[string]bool, len(scopes))
	for _, run := range b.Runs {
		if run.Account != account || !slices.Contains(scopes, run.Wallet) || !dashboardObservation(run) {
			continue
		}
		at := run.Result.ObservedAt
		observations[run.Wallet] = true
		runs = append(runs, run)
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	wallets := make([]string, 0, len(observations))
	for _, wallet := range scopes {
		if observations[wallet] {
			wallets = append(wallets, wallet)
		}
	}
	b.Runs = runs
	return b.overviewSnapshot(account, last.Sub(first) <= observationWindow), last, wallets
}

func dashboardObservation(run Run) bool {
	return (run.State == "succeeded" || run.State == "partial") &&
		run.Reason != outsideObservationWindow && !run.Result.ObservedAt.IsZero()
}
