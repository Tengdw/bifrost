package okx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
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
	Client       Requester
	Credentials  okxapi.Credentials
	AccountID    string
	BatchAt      time.Time
	Valuations   *ValuationCache
	Now          func() time.Time
	QuantityOnly bool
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
	if holdingrequest.Active(ctx) {
		c.Client = holdingsRequester{c.Client}
	}
	config, err := okxapi.ReadOnlyAccountConfig(ctx, c.Client, c.Credentials)
	if err != nil {
		if holdingrequest.Active(ctx) && errors.Is(err, okxapi.ErrReadOnlyRequired) {
			err = errors.Join(&holdingrequest.Failure{Code: holdingrequest.PermissionDenied}, err)
		}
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
	switch wallet {
	case "funding":
		err = c.funding(ctx, &r)
	case "trading":
		err = c.trading(ctx, &r)
	case "earn":
		err = c.earn(ctx, &r)
	}
	if err != nil {
		return collection.Result{}, holdingrequest.InvalidData(ctx, err)
	}

	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	r.ObservedAt = now().UTC()
	if wallet == "earn" {
		c.fixedEarn(ctx, &r)
	}
	if !c.QuantityOnly {
		valueItems(&r, book)
	}

	if wallet == "trading" {
		applyTradingMode(config, &r)
		c.tradingPositions(ctx, &r)
	}
	c.recordValuationReference(ctx, wallet, &r)
	return r, nil
}

func addBalance(r *collection.Result, wallet, key, asset string, quantity decimal.Decimal, components map[string]string) {
	if quantity.IsZero() {
		return
	}
	item := holdings.Item{Wallet: wallet, Key: key, Asset: asset, Class: "other", Quantity: quantity, QuantityUnit: asset}
	if asset == "USD" {
		item.AssetKind = "cash"
	}
	r.Items = append(r.Items, item)
	r.Components[key] = components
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
		addBalance(r, "funding", row.Ccy, row.Ccy, total, map[string]string{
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
			r.MarkIncompleteWithCode(collection.OKXFlexibleEarnBalanceInvalid, row.Ccy+" 活期简单赚币总余额不可用")
			continue
		}
		addBalance(r, "earn", row.Ccy, row.Ccy, total, map[string]string{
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
	evidence := accountEvidence(r)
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

func (c Collector) trading(ctx context.Context, r *collection.Result) error {
	var balances []tradingBalance
	if err := c.Client.Get(ctx, c.Credentials, tradingPath, nil, &balances); err != nil {
		return fmt.Errorf("OKX trading balance: %w", err)
	}
	if len(balances) != 1 || balances[0].Details == nil {
		return errors.New("OKX trading response has no single account balance")
	}
	balance := balances[0]
	seen := make(map[string]bool, len(balance.Details))
	for _, row := range balance.Details {
		if err := checkCurrency(row.Ccy, seen); err != nil {
			return err
		}
		eq, err := decimal.NewFromString(row.Eq)
		if err != nil {
			r.MarkIncomplete(row.Ccy + " 交易净权益数量不可用")
			continue
		}
		addBalance(r, "trading", row.Ccy, row.Ccy, eq, map[string]string{
			"eq": row.Eq, "eqUsd": row.EqUsd, "cashBal": row.CashBal, "isoEq": row.IsoEq,
			"upl": row.Upl, "liab": row.Liab, "autoLendStatus": row.AutoLendStatus, "autoLendMtAmt": row.AutoLendMtAmt,
		})
	}
	evidence := accountEvidence(r)
	evidence["okxBalanceUpdatedAtMillis"] = balance.UTime
	evidence["okxTotalEqUsd"] = balance.TotalEq
	return nil
}

func valueItems(r *collection.Result, book *collection.PriceBook) {
	for idx := range r.Items {
		item := &r.Items[idx]
		quote, ok := book.ResolveOKX(item.Asset, item.Class, r.ObservedAt)
		if !ok {
			r.MissingPrice(item.Asset)
			continue
		}
		item.Price = &quote.Price
		item.QuoteCurrency = "USD"
		r.Quotes[item.Key] = quote
	}
}
