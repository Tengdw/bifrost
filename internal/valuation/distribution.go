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

func distributionTarget(states []quantity.WalletState) time.Time {
	var at time.Time
	for _, state := range states {
		if state.Latest != nil && state.Latest.TargetAt.After(at) {
			at = state.Latest.TargetAt
		}
	}
	return at
}

func disputedAssets(scope AccountScope, states []quantity.WalletState, baseline []*quantity.Snapshot) map[assetKey]dispute {
	disputed := make(map[assetKey]dispute)
	if len(states) < 2 {
		return disputed
	}
	target := distributionTarget(states)
	allFresh := true
	for _, state := range states {
		allFresh = allFresh && isFresh(state, target)
	}
	if allFresh {
		return disputed
	}
	if baseline[0] != nil {
		staleAssets := make(map[assetKey]bool)
		for i, state := range states {
			if isFresh(state, target) {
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
			for asset, change := range distributionChange(scope.Provider, baseline[i], state.Confirmed) {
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
		at := state.Confirmed.Observation.TargetAt
		for _, version := range state.Confirmed.Versions {
			asset := holdingFrom(version, scope.Provider).assetKey()
			if version.Present && at.After(disputed[asset].latest) {
				disputed[asset] = dispute{latest: at}
			}
		}
	}
	return disputed
}

func distributionChange(provider string, before, after *quantity.Snapshot) map[assetKey]decimal.Decimal {
	changes := make(map[assetKey]decimal.Decimal)
	for _, v := range before.Versions {
		key := holdingFrom(v, provider).assetKey()
		changes[key] = changes[key].Sub(v.Quantity)
	}
	for _, v := range after.Versions {
		key := holdingFrom(v, provider).assetKey()
		changes[key] = changes[key].Add(v.Quantity)
	}
	return changes
}
