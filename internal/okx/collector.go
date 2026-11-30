package okx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdings"
	"bifrost/internal/okxapi"

	"github.com/shopspring/decimal"
)

const (
	fundingPath = "/api/v5/asset/balances"
	earnPath    = "/api/v5/finance/savings/balance"
	tradingPath = "/api/v5/account/balance"
)

type Requester = okxapi.Requester

type Collector struct {
	Client      Requester
	Credentials okxapi.Credentials
	AccountID   string
	BatchAt     time.Time
	Valuations  *ValuationCache
	Now         func() time.Time
}

func (c Collector) Collect(ctx context.Context, wallet string, book *collection.PriceBook) (collection.Result, error) {
	if c.Client == nil {
		return collection.Result{}, errors.New("OKX client is required")
	}
	switch wallet {
	case "funding", "trading", "earn":
	default:
		return collection.Result{}, errors.New("unsupported OKX wallet")
	}
	if c.Credentials.AccountID == "" {
		c.Credentials.AccountID = c.AccountID
	}
	config, err := okxapi.ReadOnlyAccountConfig(ctx, c.Client, c.Credentials)
	if err != nil {
		return collection.Result{}, fmt.Errorf("OKX account configuration: %w", err)
	}

	r := collection.Result{
		Complete:   true,
		Items:      []holdings.Item{},
		Positions:  []collection.Position{},
		Reasons:    []string{},
		Quotes:     map[string]collection.Quote{},
		Components: map[string]map[string]string{},
	}
	var tradingTotals tradingValuation
	switch wallet {
	case "funding":
		err = c.funding(ctx, &r)
	case "trading":
		tradingTotals, err = c.trading(ctx, &r)
	case "earn":
		err = c.earn(ctx, &r)
	}
	if err != nil {
		return collection.Result{}, err
	}

	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	r.ObservedAt = now().UTC()
	pricedSubtotal, allPriced := valueItems(&r, book)
	c.reconcile(ctx, wallet, &r, pricedSubtotal, allPriced, tradingTotals)

	if wallet == "trading" {
		applyTradingMode(config, &r)
		c.tradingPositions(ctx, &r)
	}
	return r, nil
}

func addBalance(r *collection.Result, wallet, asset string, quantity decimal.Decimal, components map[string]string) {
	if quantity.IsZero() {
		return
	}
	item := holdings.Item{Wallet: wallet, Key: asset, Asset: asset, Class: "other", Quantity: quantity, QuantityUnit: asset}
	if asset == "USD" {
		item.AssetKind = "cash"
	}
	r.Items = append(r.Items, item)
	r.Components[asset] = components
}

func validIdentity(value string) bool {
	return value != "" && strings.TrimSpace(value) == value
}

func checkCurrency(asset string, seen map[string]bool) error {
	if !validIdentity(asset) || seen[asset] {
		return errors.New("missing or duplicate OKX balance currency")
	}
	seen[asset] = true
	return nil
}

type fundingBalance struct {
	Ccy, Bal, AvailBal, FrozenBal string
}

func (c Collector) funding(ctx context.Context, r *collection.Result) error {
	var balances []fundingBalance
	if err := c.Client.Get(ctx, c.Credentials, fundingPath, nil, &balances); err != nil {
		return fmt.Errorf("OKX funding balance: %w", err)
	}
	if balances == nil {
		return errors.New("OKX funding response has no balance list")
	}
	seen := make(map[string]bool, len(balances))
	for _, row := range balances {
		if err := checkCurrency(row.Ccy, seen); err != nil {
			return err
		}
		total, err := decimal.NewFromString(row.Bal)
		if err != nil || total.IsNegative() {
			r.MarkIncomplete(row.Ccy + " 资金总余额不可用")
			continue
		}
		if !balanceMatches(total, row.AvailBal, row.FrozenBal) {
			r.MarkIncomplete(row.Ccy + " 资金总余额与可用、冻结余额无法核对")
		}
		addBalance(r, "funding", row.Ccy, total, map[string]string{
			"bal": row.Bal, "availBal": row.AvailBal, "frozenBal": row.FrozenBal,
		})
	}
	return nil
}

type earnBalance struct {
	Ccy, Amt, LoanAmt, PendingAmt, Earnings string
}

func (c Collector) earn(ctx context.Context, r *collection.Result) error {
	var balances []earnBalance
	if err := c.Client.Get(ctx, c.Credentials, earnPath, nil, &balances); err != nil {
		return fmt.Errorf("OKX simple earn balance: %w", err)
	}
	if balances == nil {
		return errors.New("OKX simple earn response has no balance list")
	}
	seen := make(map[string]bool, len(balances))
	for _, row := range balances {
		if err := checkCurrency(row.Ccy, seen); err != nil {
			return err
		}
		total, err := decimal.NewFromString(row.Amt)
		if err != nil || total.IsNegative() {
			r.MarkIncomplete(row.Ccy + " 活期简单赚币总余额不可用")
			continue
		}
		if !balanceMatches(total, row.LoanAmt, row.PendingAmt) {
			r.MarkIncomplete(row.Ccy + " 活期总余额与已出借、待出借余额无法核对")
		}
		addBalance(r, "earn", row.Ccy, total, map[string]string{
			"amt": row.Amt, "loanAmt": row.LoanAmt, "pendingAmt": row.PendingAmt, "earnings": row.Earnings,
		})
	}
	return nil
}

func balanceMatches(total decimal.Decimal, first, second string) bool {
	a, aErr := decimal.NewFromString(first)
	b, bErr := decimal.NewFromString(second)
	return aErr == nil && bErr == nil && !a.IsNegative() && !b.IsNegative() && a.Add(b).Equal(total)
}

type tradingBalance struct {
	TotalEq, UTime string
	Details        []struct {
		Ccy, Eq, EqUsd, CashBal, IsoEq, Upl, Liab string
		AutoLendStatus, AutoLendMtAmt             string
	}
}

func applyTradingMode(config okxapi.AccountConfiguration, r *collection.Result) {
	evidence := reconciliation(r)
	evidence["okxAccountLevel"], evidence["okxPositionMode"] = config.AccountLevel, config.PositionMode
	switch config.AccountLevel {
	case "1", "2", "3", "4":
		r.Mode = config.AccountLevel
	default:
		r.MarkIncomplete("OKX 交易账户模式待核对")
	}
	switch config.PositionMode {
	case "net_mode":
	case "long_short_mode":
		if config.AccountLevel == "4" {
			r.MarkIncomplete("OKX 组合保证金账户的仓位模式待核对")
		}
	case "":
		r.MarkIncomplete("OKX 交易仓位模式不可用")
	default:
		r.MarkIncomplete("OKX 交易仓位模式待核对")
	}
}

type tradingValuation struct {
	total, perCurrency *decimal.Decimal
}

func (c Collector) trading(ctx context.Context, r *collection.Result) (tradingValuation, error) {
	var valuation tradingValuation
	var balances []tradingBalance
	if err := c.Client.Get(ctx, c.Credentials, tradingPath, nil, &balances); err != nil {
		return valuation, fmt.Errorf("OKX trading balance: %w", err)
	}
	if len(balances) != 1 || balances[0].Details == nil {
		return valuation, errors.New("OKX trading response has no single account balance")
	}
	balance := balances[0]
	seen := make(map[string]bool, len(balance.Details))
	sumEqUSD := decimal.Zero
	hasCompleteEqUSD := true
	for _, row := range balance.Details {
		if err := checkCurrency(row.Ccy, seen); err != nil {
			return valuation, err
		}
		eq, err := decimal.NewFromString(row.Eq)
		if err != nil {
			hasCompleteEqUSD = false
			r.MarkIncomplete(row.Ccy + " 交易净权益数量不可用")
			continue
		}
		eqUSD, err := decimal.NewFromString(row.EqUsd)
		if err != nil {
			hasCompleteEqUSD = false
			r.MarkIncomplete(row.Ccy + " 交易净权益缺少 OKX USD 核对金额")
		} else {
			sumEqUSD = sumEqUSD.Add(eqUSD)
			if !eqUSD.IsZero() && eq.Sign() != eqUSD.Sign() {
				r.MarkIncomplete(row.Ccy + " 交易净权益数量与 OKX USD 金额不一致")
			}
		}
		addBalance(r, "trading", row.Ccy, eq, map[string]string{
			"eq": row.Eq, "eqUsd": row.EqUsd, "cashBal": row.CashBal, "isoEq": row.IsoEq,
			"upl": row.Upl, "liab": row.Liab, "autoLendStatus": row.AutoLendStatus, "autoLendMtAmt": row.AutoLendMtAmt,
		})
	}
	evidence := reconciliation(r)
	evidence["okxBalanceUpdatedAtMillis"] = balance.UTime
	if hasCompleteEqUSD {
		valuation.perCurrency = &sumEqUSD
		evidence["okxPerCurrencyEqUsd"] = sumEqUSD.String()
	}
	total, err := decimal.NewFromString(balance.TotalEq)
	if err != nil {
		r.MarkIncomplete("交易账户缺少 OKX TotalEq 核对金额")
		return valuation, nil
	}
	evidence["okxTotalEqUsd"] = total.String()
	if hasCompleteEqUSD && total.Sub(sumEqUSD).Abs().GreaterThan(usdCent) {
		r.MarkIncomplete("交易账户总净权益与逐币净权益无法核对")
	}
	valuation.total = &total
	return valuation, nil
}

func valueItems(r *collection.Result, book *collection.PriceBook) (decimal.Decimal, bool) {
	total := decimal.Zero
	allPriced := true
	for idx := range r.Items {
		item := &r.Items[idx]
		quote, ok := book.ResolveOKX(item.Asset, item.Class, r.ObservedAt)
		if !ok {
			r.MissingPrice(item.Asset)
			allPriced = false
			continue
		}
		item.Price = &quote.Price
		item.QuoteCurrency = "USD"
		r.Quotes[item.Key] = quote
		total = total.Add(item.Quantity.Mul(quote.Price))
	}
	return total, allPriced
}
