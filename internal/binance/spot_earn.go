package binance

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

func (c Collector) spotEarnCandidate(asset string, at time.Time) string {
	underlying, prefixed := strings.CutPrefix(asset, "LD")
	if !prefixed || underlying == "" {
		return ""
	}
	if _, priced := c.Prices.Resolve(asset, "other", at); priced {
		return ""
	}
	return underlying
}

func (c Collector) reconcileSpotEarn(ctx context.Context, r *observation) {
	candidates := map[string]string{}
	for _, item := range r.Items {
		if slices.Contains(c.IgnoredAssets, item.Asset) {
			continue
		}
		underlying := c.spotEarnCandidate(item.Asset, r.ObservedAt)
		if item.Quantity.IsPositive() && underlying != "" {
			candidates[item.Asset] = underlying
		}
	}
	if len(candidates) == 0 {
		return
	}

	spot, earn, err := c.spotEarnWalletDetails(ctx)
	if err != nil {
		r.MarkIncomplete("钱包明细不可用，现货赚币归属待核对")
		return
	}
	if !c.spotWalletMatches(r, spot) {
		r.MarkIncomplete("现货钱包普通币明细未对齐，现货赚币归属待核对")
		return
	}

	for asset, underlying := range candidates {
		if _, inSpot := spot[asset]; inSpot || !earn[underlying].IsPositive() {
			delete(candidates, asset)
		}
	}
	if len(candidates) == 0 {
		return
	}
	flexible, err := c.spotEarnFlexibleAssets(ctx)
	if err != nil {
		r.MarkIncomplete("活期赚币持仓不可用，现货赚币归属待核对")
		return
	}

	// LD 份额与底层币数量口径不同，钱包和产品只佐证底层币的归属。
	r.Items = slices.DeleteFunc(r.Items, func(item holdings.Item) bool {
		underlying := candidates[item.Asset]
		if !item.Quantity.IsPositive() || !flexible[underlying] {
			return false
		}
		r.Components[item.Key]["earnShadowAsset"] = underlying
		return true
	})
}

func (c Collector) spotEarnWalletDetails(ctx context.Context) (spot, earn map[string]decimal.Decimal, err error) {
	var wallets []struct {
		WalletName    string
		AssetBalances []struct{ Asset, Free, Locked string }
	}
	ctx = holdingrequest.WithOperation(ctx, holdingrequest.SpotEarnReconcile, 0)
	if err := c.Client.Do(ctx, "GET", "/sapi/v1/asset/wallet/balance", url.Values{"needBalanceDetail": {"true"}}, &wallets); err != nil {
		return nil, nil, err
	}
	details := map[string]map[string]decimal.Decimal{}
	for _, wallet := range wallets {
		if wallet.WalletName != "Spot" && wallet.WalletName != "Earn" {
			continue
		}
		if len(wallet.AssetBalances) == 0 || details[wallet.WalletName] != nil {
			return nil, nil, fmt.Errorf("empty or duplicate spot or earn wallet detail")
		}
		balances := make(map[string]decimal.Decimal, len(wallet.AssetBalances))
		for _, row := range wallet.AssetBalances {
			if _, duplicate := balances[row.Asset]; duplicate || row.Asset == "" {
				return nil, nil, fmt.Errorf("missing or duplicate wallet detail asset")
			}
			free, freeErr := decimal.NewFromString(row.Free)
			locked, lockedErr := decimal.NewFromString(row.Locked)
			if freeErr != nil || lockedErr != nil || free.IsNegative() || locked.IsNegative() {
				return nil, nil, fmt.Errorf("invalid wallet detail balance")
			}
			balances[row.Asset] = free.Add(locked)
		}
		details[wallet.WalletName] = balances
	}
	if details["Spot"] == nil || details["Earn"] == nil {
		return nil, nil, fmt.Errorf("spot or earn wallet detail missing")
	}
	return details["Spot"], details["Earn"], nil
}

func (c Collector) spotWalletMatches(r *observation, spot map[string]decimal.Decimal) bool {
	ordinary := map[string]decimal.Decimal{}
	for _, item := range r.Items {
		if c.spotEarnCandidate(item.Asset, r.ObservedAt) != "" {
			continue
		}
		if _, duplicate := ordinary[item.Asset]; duplicate {
			return false
		}
		ordinary[item.Asset] = item.Quantity
	}
	// 钱包明细没有分页总数。至少要有一项非零普通现货可核对，并双向核对其全集，以识别可能被截断的明细。
	if len(ordinary) == 0 {
		return false
	}
	for asset, quantity := range spot {
		if quantity.IsZero() || c.spotEarnCandidate(asset, r.ObservedAt) != "" {
			continue
		}
		accountQuantity, ok := ordinary[asset]
		if !ok || !accountQuantity.Equal(quantity) {
			return false
		}
		delete(ordinary, asset)
	}
	return len(ordinary) == 0
}

func (c Collector) spotEarnFlexibleAssets(ctx context.Context) (map[string]bool, error) {
	const pageSize = 100
	assets := map[string]bool{}
	seen := map[string]bool{}
	total := -1
	for page := 1; page <= 10000; page++ {
		var body struct {
			Rows *[]struct {
				ProductID                                          string `json:"productId"`
				Asset, TotalAmount, CollateralAmount, RedeemingAmt string
			}
			Total *int
		}
		params := url.Values{"current": {fmt.Sprint(page)}, "size": {fmt.Sprint(pageSize)}}
		if err := c.Client.Do(ctx, "GET", "/sapi/v1/simple-earn/flexible/position", params, &body); err != nil {
			return nil, err
		}
		if body.Total == nil || *body.Total < 0 || body.Rows == nil || len(*body.Rows) > pageSize {
			return nil, fmt.Errorf("invalid flexible position page")
		}
		if total >= 0 && total != *body.Total {
			return nil, fmt.Errorf("flexible position total changed during pagination")
		}
		total = *body.Total
		for _, row := range *body.Rows {
			if row.ProductID == "" || row.Asset == "" || seen[row.ProductID] {
				return nil, fmt.Errorf("missing or duplicate flexible position identity")
			}
			seen[row.ProductID] = true
			amount, amountErr := decimal.NewFromString(row.TotalAmount)
			collateral, collateralErr := num(row.CollateralAmount)
			redeeming, redeemingErr := num(row.RedeemingAmt)
			if amountErr != nil || collateralErr != nil || redeemingErr != nil || amount.IsNegative() {
				return nil, fmt.Errorf("invalid flexible position balance")
			}
			if amount.IsPositive() && collateral.IsZero() && redeeming.IsZero() {
				assets[row.Asset] = true
			}
		}
		if len(seen) == total {
			return assets, nil
		}
		if len(seen) > total || len(*body.Rows) == 0 {
			break
		}
	}
	return nil, fmt.Errorf("incomplete flexible position pagination")
}
