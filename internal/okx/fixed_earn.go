package okx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/okxapi"

	"github.com/shopspring/decimal"
)

const (
	fixedEarnKeyPrefix = "fixed:"
	fixedEarnPageSize  = 100
)

type fixedEarnBill struct {
	BillID, Type, Ccy, BalChg, Ts string
}

func (c Collector) fixedEarn(ctx context.Context, r *collection.Result) {
	deadline := time.Now().Add(valuationWindow)
	if batchDeadline, ok := ctx.Deadline(); ok {
		// 账单读取失败时仍给活期核对结果留出返回时间。
		if latest := batchDeadline.Add(-time.Second); latest.Before(deadline) {
			deadline = latest
		}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	principal, err := c.fixedEarnPrincipal(ctx, r.ObservedAt.UnixMilli())
	if err != nil {
		r.MarkIncompleteWithCode(collection.OKXFixedEarnPrincipalUnverified, err.Error())
		var failure *holdingrequest.Failure
		if errors.As(err, &failure) {
			r.AddQuantityFailureCode(failure.Code)
		}
		return
	}
	for _, ccy := range slices.Sorted(maps.Keys(principal)) {
		quantity := principal[ccy]
		if quantity.IsNegative() {
			r.MarkIncompleteWithCode(collection.OKXFixedEarnPrincipalUnverified, ccy+" 定期简单赚币本金为负，账单待核对")
			continue
		}
		addBalance(r, "earn", fixedEarnKeyPrefix+ccy, ccy, quantity, map[string]string{
			"product": "fixed", "principal": quantity.String(), "principalSource": okxapi.AssetBillsHistory,
		})
	}
}

func (c Collector) fixedEarnPrincipal(ctx context.Context, observedMillis int64) (map[string]decimal.Decimal, error) {
	principal := make(map[string]decimal.Decimal)
	seen := make(map[uint64]fixedEarnBill)
	pageNumber := 0
	for _, billType := range [...]string{"339", "340", "341", "342"} {
		query := url.Values{"type": {billType}, "pagingType": {"2"}, "limit": {strconv.Itoa(fixedEarnPageSize)}}
		var after uint64
		for {
			var page []fixedEarnBill
			if err := ctx.Err(); err != nil {
				return nil, fixedEarnReadError(billType, err)
			}
			pageNumber++
			requestCtx := holdingrequest.WithOperation(ctx, holdingrequest.EarnFixedBills, pageNumber)
			if err := c.Client.Get(requestCtx, c.Credentials, okxapi.AssetBillsHistory, query, &page); err != nil {
				return nil, fixedEarnReadError(billType, err)
			}
			if ctx.Err() != nil || page == nil {
				return nil, fixedEarnReadError(billType, ctx.Err())
			}
			if len(page) == 0 {
				break
			}
			if len(page) > fixedEarnPageSize {
				return nil, errors.New("OKX 定期简单赚币本金账单分页无效")
			}

			last := after
			for _, bill := range page {
				id, err := strconv.ParseUint(bill.BillID, 10, 64)
				if err != nil || id == 0 || last != 0 && id > last {
					return nil, errors.New("OKX 定期简单赚币本金账单分页无效")
				}
				last = id
				if previous, ok := seen[id]; ok {
					if previous != bill {
						return nil, errors.New("OKX 定期简单赚币本金账单 ID 冲突")
					}
					continue
				}
				seen[id] = bill
				if bill.Type == "343" || bill.Type == "344" {
					continue
				}
				if bill.Type != billType {
					return nil, errors.New("OKX 定期简单赚币本金账单类型与查询不符")
				}
				millis, err := strconv.ParseInt(bill.Ts, 10, 64)
				if err != nil || millis <= 0 {
					return nil, errors.New("OKX 定期简单赚币本金账单时间无效")
				}
				change, err := decimal.NewFromString(bill.BalChg)
				if err != nil || !validIdentity(bill.Ccy) {
					return nil, errors.New("OKX 定期简单赚币本金账单金额或币种无效")
				}
				if millis <= observedMillis {
					principal[bill.Ccy] = principal[bill.Ccy].Sub(change)
				}
			}
			if last == after {
				return nil, errors.New("OKX 定期简单赚币本金账单分页停滞")
			}
			// 短页仍可能有更旧账单，只有空页确认该类型已经读完。
			after = last
			query.Set("after", page[len(page)-1].BillID)
		}
	}
	return principal, nil
}

func fixedEarnReadError(billType string, err error) error {
	var apiErr *okxapi.APIError
	var throttled interface{ RetryDelay() time.Duration }
	var failure *holdingrequest.Failure
	switch {
	case errors.As(err, &failure):
		return fmt.Errorf("OKX 定期简单赚币本金账单读取失败：%w", failure)
	case errors.As(err, &apiErr):
		return fmt.Errorf("OKX 定期简单赚币本金账单读取失败（%s）：%w", billType, apiErr)
	case errors.As(err, &throttled):
		return fmt.Errorf("OKX 定期简单赚币本金账单达到请求限速（%s）", billType)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fmt.Errorf("OKX 定期简单赚币本金账单未能在采集窗口内读完（%s）", billType)
	default:
		return fmt.Errorf("OKX 定期简单赚币本金账单读取失败（%s）", billType)
	}
}
