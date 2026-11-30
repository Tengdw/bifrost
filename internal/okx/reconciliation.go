package okx

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"

	"bifrost/internal/collection"

	"github.com/shopspring/decimal"
)

const (
	assetValuationPath = "/api/v5/asset/asset-valuation"
	valuationWindow    = 2 * time.Minute
	valuationRateLimit = time.Second
)

var (
	usdCent             = decimal.New(1, -2)
	coveragePriceMargin = decimal.New(1, -2)
)

type accountValuation struct {
	TotalBal, Ts string
	Details      map[string]string
}

type valuationRequest struct {
	done      chan struct{}
	expiresAt time.Time
	response  accountValuation
	err       error
}

type valuationKey struct {
	account string
	batchAt time.Time
}

// ValuationCache freezes the first valuation outcome for each account in a batch.
type ValuationCache struct {
	mu       sync.Mutex
	requests map[valuationKey]*valuationRequest
	nextCall map[string]time.Time
}

func (c Collector) accountValuation(ctx context.Context) (accountValuation, error) {
	if c.Valuations == nil || c.AccountID == "" || c.BatchAt.IsZero() {
		return c.loadAccountValuation(ctx)
	}
	cache := c.Valuations
	key := valuationKey{account: c.AccountID, batchAt: c.BatchAt.UTC()}
	cache.mu.Lock()
	now := time.Now()
	for oldKey, request := range cache.requests {
		if !request.expiresAt.IsZero() && !now.Before(request.expiresAt) {
			delete(cache.requests, oldKey)
		}
	}
	for account, next := range cache.nextCall {
		if !now.Before(next) {
			delete(cache.nextCall, account)
		}
	}
	if request := cache.requests[key]; request != nil {
		cache.mu.Unlock()
		select {
		case <-ctx.Done():
			return accountValuation{}, ctx.Err()
		case <-request.done:
			return request.response, request.err
		}
	}
	if cache.requests == nil {
		cache.requests = make(map[valuationKey]*valuationRequest)
	}
	request := &valuationRequest{done: make(chan struct{})}
	cache.requests[key] = request
	cache.mu.Unlock()

	if request.err = cache.waitForRequestSlot(ctx, c.AccountID); request.err == nil {
		request.response, request.err = c.loadAccountValuation(ctx)
	}
	cache.mu.Lock()
	request.expiresAt = time.Now().Add(valuationWindow)
	if deadline, ok := ctx.Deadline(); ok && deadline.After(request.expiresAt) {
		request.expiresAt = deadline
	}
	close(request.done)
	cache.mu.Unlock()
	return request.response, request.err
}

func (cache *ValuationCache) waitForRequestSlot(ctx context.Context, account string) error {
	// 相邻批次分别请求估值，同时遵守同一 OKX 账户的请求间隔。
	for ctx.Err() == nil {
		cache.mu.Lock()
		now := time.Now()
		wait := cache.nextCall[account].Sub(now)
		if wait <= 0 {
			if cache.nextCall == nil {
				cache.nextCall = make(map[string]time.Time)
			}
			cache.nextCall[account] = now.Add(valuationRateLimit)
			cache.mu.Unlock()
			return nil
		}
		cache.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (c Collector) loadAccountValuation(ctx context.Context) (accountValuation, error) {
	var data []accountValuation
	if err := c.Client.Get(ctx, c.Credentials, assetValuationPath, url.Values{"ccy": {"USD"}}, &data); err != nil {
		return accountValuation{}, err
	}
	if len(data) != 1 || data[0].Details == nil {
		return accountValuation{}, errors.New("missing OKX account valuation")
	}
	return data[0], nil
}

func reconciliation(r *collection.Result) map[string]string {
	// 账户级核对证据单独保留，避免成为一条持仓。
	const key = "okx:reconciliation"
	if r.Components[key] == nil {
		r.Components[key] = map[string]string{}
	}
	return r.Components[key]
}

func (c Collector) reconcile(ctx context.Context, wallet string, r *collection.Result, pricedSubtotal decimal.Decimal, allPriced bool, trading tradingValuation) {
	response, err := c.accountValuation(ctx)
	if err != nil {
		blockAttribution(r, "OKX 账户分项估值不可用")
		return
	}
	evidence := reconciliation(r)
	evidence["okxValuationAtMillis"] = response.Ts
	evidence["okxAccountTotalUsd"] = response.TotalBal
	millis, err := strconv.ParseInt(response.Ts, 10, 64)
	if err != nil || millis <= 0 || time.UnixMilli(millis).Sub(r.ObservedAt).Abs() > valuationWindow {
		blockAttribution(r, "OKX 账户分项估值与持仓观察时间无法核对")
		return
	}
	parts, partsTotal, invalidPart := response.parseParts()
	if invalidPart != "" {
		evidence["okxInvalidValuationPart"] = invalidPart
		blockAttribution(r, "OKX 账户分项估值金额缺失或无效")
		return
	}
	official := parts[wallet]
	evidence["okxWalletValueUsd"] = official.String()
	evidence["okxAccountPartsUsd"] = partsTotal.String()
	total, err := decimal.NewFromString(response.TotalBal)
	if err != nil {
		blockAttribution(r, "OKX 账户总估值金额缺失或无效")
		return
	}
	if total.Sub(partsTotal).Abs().GreaterThan(usdCent) {
		blockAttribution(r, "OKX 账户总估值与官方分项合计不一致")
		return
	}
	if wallet == "trading" {
		// 先在 OKX 的报价口径内核对，再单独记录统一报价造成的 USD 差额。
		if trading.total == nil {
			blockAttribution(r, "OKX 交易净权益归属无法核对")
			return
		}
		if allPriced {
			evidence["commonQuoteDeltaUsd"] = pricedSubtotal.Sub(*trading.total).String()
		}
		overlap := scopeOverage(official, *trading.total) ||
			trading.perCurrency != nil && scopeOverage(official, *trading.perCurrency)
		if overlap {
			blockAttribution(r, "交易净权益超出 OKX 交易分项估值，归属待核对")
		} else if coverageDifference(official, *trading.total) {
			r.MarkIncomplete("交易账户总净权益不足以解释 OKX 交易分项估值")
		}
		return
	}
	if wallet == "funding" && !parts["classic"].IsZero() {
		evidence["okxClassicValueUsd"] = parts["classic"].String()
		r.MarkIncomplete("OKX 旧账户分项存在未覆盖的资产")
	}
	if allPriced {
		evidence["commonQuoteDeltaUsd"] = pricedSubtotal.Sub(official).String()
	}
	// 资金和理财数量均非负。即使缺价，已估值小计超出分项金额仍需核对。
	if scopeOverage(official, pricedSubtotal) {
		if wallet == "earn" {
			blockAttribution(r, "活期简单赚币超出 OKX 金融账户分项估值，归属待核对")
		} else {
			blockAttribution(r, "资金余额超出 OKX 资金账户分项估值，归属待核对")
		}
		return
	}
	if allPriced && coverageDifference(official, pricedSubtotal) {
		if wallet == "earn" {
			r.MarkIncomplete("活期简单赚币无法解释 OKX 金融账户分项估值")
		} else {
			r.MarkIncomplete("资金余额不足以解释 OKX 资金账户分项估值")
		}
	}
}

func (v accountValuation) parseParts() (parts map[string]decimal.Decimal, total decimal.Decimal, invalidPart string) {
	parts = make(map[string]decimal.Decimal, 4)
	total = decimal.Zero
	for _, name := range [...]string{"funding", "trading", "earn", "classic"} {
		raw := v.Details[name]
		// classic 已废弃。缺省或空字符串等同于零。
		if name == "classic" && raw == "" {
			continue
		}
		part, err := decimal.NewFromString(raw)
		if err != nil || (name != "trading" && part.IsNegative()) {
			return nil, decimal.Zero, name
		}
		parts[name] = part
		total = total.Add(part)
	}
	return parts, total, ""
}

func blockAttribution(r *collection.Result, reason string) {
	r.MarkIncomplete(reason)
	// 保留原始数量。归属未核对的金额不能与其他范围的资产一同计入小计。
	for i := range r.Items {
		item := &r.Items[i]
		item.Price = nil
		item.QuoteCurrency = ""
		delete(r.Quotes, item.Key)
		r.Components[item.Key]["valuationBlockedReason"] = reason
	}
}

func scopeOverage(official, observed decimal.Decimal) bool {
	// 百分比容差会在大额账号中掩盖跨范围重复观察。超额只容许到分的舍入差。
	return observed.Sub(official).GreaterThan(usdCent)
}

func coverageDifference(official, observed decimal.Decimal) bool {
	// 未覆盖金额可能来自小幅报价或观察时间差异，保持有向核对的不足金额容限。
	tolerance := decimal.Max(usdCent, official.Abs().Mul(coveragePriceMargin))
	return official.Sub(observed).Abs().GreaterThan(tolerance)
}
