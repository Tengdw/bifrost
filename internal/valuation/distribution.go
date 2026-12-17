package valuation

import (
	"time"

	"bifrost/internal/quantity"

	"github.com/shopspring/decimal"
)

type assetKey struct{ instrument, unit string }

func (h Holding) assetKey() assetKey { return assetKey{h.InstrumentKey, h.Unit} }

type dispute struct {
	useBaseline bool
	// 没有完整基线时，只计较新确认的归属，旧钱包中同标的可能已经转出。
	latest time.Time
}

func distributionAttempt(states []quantity.WalletState) *quantity.Attempt {
	var latest *quantity.Attempt
	for _, state := range states {
		attempt := state.Latest
		if attempt == nil {
			continue
		}
		if latest == nil || attempt.TargetAt.After(latest.TargetAt) ||
			(attempt.TargetAt.Equal(latest.TargetAt) && attemptTime(attempt).After(attemptTime(latest))) {
			latest = attempt
		}
	}
	return latest
}

func attemptTime(attempt *quantity.Attempt) time.Time {
	for _, at := range []*time.Time{attempt.ObservedAt, attempt.FinishedAt, attempt.StartedAt} {
		if at != nil {
			return *at
		}
	}
	return attempt.TargetAt
}

func inDistribution(state quantity.WalletState, attempt *quantity.Attempt) bool {
	return attempt != nil && isFresh(state, attempt.TargetAt) && state.Latest.ID == attempt.ID
}

func disputedAssets(scope AccountScope, states []quantity.WalletState, baseline []*quantity.Snapshot) map[assetKey]dispute {
	disputed := make(map[assetKey]dispute)
	if len(states) < 2 {
		return disputed
	}
	attempt := distributionAttempt(states)
	allFresh := true
	for _, state := range states {
		allFresh = allFresh && inDistribution(state, attempt)
	}
	if allFresh {
		return disputed
	}
	if baseline[0] != nil {
		staleAssets := make(map[assetKey]bool)
		for i, state := range states {
			if inDistribution(state, attempt) {
				continue
			}
			// 钱包失去确认时仍可能贡献这些余额。这些标的有跨钱包重复计入风险。
			for _, snapshot := range []*quantity.Snapshot{baseline[i], state.Confirmed} {
				for _, version := range snapshot.Versions {
					if !version.Quantity.IsZero() {
						staleAssets[holdingFrom(version, scope.Provider).assetKey()] = true
					}
				}
			}
		}
		netChanges := make(map[assetKey]decimal.Decimal)
		for i, state := range states {
			for asset, change := range distributionChange(scope.Provider, scope.Wallets[i], baseline[i], state.Confirmed) {
				if staleAssets[asset] && !change.IsZero() {
					disputed[asset] = dispute{useBaseline: true}
				}
				netChanges[asset] = netChanges[asset].Add(change)
			}
		}
		for asset, change := range netChanges {
			// 其余钱包未确认的净减少也可能转入此前空仓的钱包。
			if change.IsNegative() {
				disputed[asset] = dispute{useBaseline: true}
			}
		}
		return disputed
	}
	for _, state := range states {
		if state.Confirmed == nil {
			continue
		}
		at := attemptTime(&state.Confirmed.Observation)
		for _, version := range state.Confirmed.Versions {
			asset := holdingFrom(version, scope.Provider).assetKey()
			if version.Present && at.After(disputed[asset].latest) {
				disputed[asset] = dispute{latest: at}
			}
		}
	}
	return disputed
}

func distributionChange(provider, wallet string, before, after *quantity.Snapshot) map[assetKey]decimal.Decimal {
	// 币安直接美股只出现在资金钱包，股数减少无法转入其他已接入钱包。
	changes := make(map[assetKey]decimal.Decimal)
	for _, v := range before.Versions {
		if provider == "binance" && wallet == "funding" && v.Class == "us_equity" {
			continue
		}
		key := holdingFrom(v, provider).assetKey()
		changes[key] = changes[key].Sub(v.Quantity)
	}
	for _, v := range after.Versions {
		if provider == "binance" && wallet == "funding" && v.Class == "us_equity" {
			continue
		}
		key := holdingFrom(v, provider).assetKey()
		changes[key] = changes[key].Add(v.Quantity)
	}
	return changes
}
