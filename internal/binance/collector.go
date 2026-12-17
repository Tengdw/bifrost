package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

type Requester interface {
	Do(context.Context, string, string, url.Values, any) error
}
type EquityCloseSource interface {
	CloseQuote(context.Context, string, time.Time) (Quote, bool)
}

type EquityQuoteSource interface {
	Quote(context.Context, string, time.Time) (Quote, bool)
}

type Collector struct {
	EquityCloses  EquityCloseSource
	EquityQuotes  EquityQuoteSource
	SnapshotAt    time.Time
	IgnoredAssets []string
	Client        Requester
	Prices        *PriceBook
	QuantityOnly  bool
	Now           func() time.Time
	BStocks       map[string]bool
	MarketOpen    func(context.Context, string, time.Time) (bool, error)
}
type Result = collection.Result
type Position = collection.Position

type observation struct {
	Result
	blocked map[string]bool
}

func (c Collector) Collect(ctx context.Context, wallet string) (Result, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	r := observation{Result: Result{ObservedAt: now().UTC(), Complete: true, Reasons: []string{}, Items: []holdings.Item{}, Positions: []Position{}, Quotes: map[string]Quote{}, Components: map[string]map[string]string{}}, blocked: map[string]bool{}}
	var err error
	switch wallet {
	case "spot":
		err = c.spot(ctx, &r)
	case "funding":
		err = c.funding(ctx, &r)
	case "earn":
		err = c.earn(ctx, &r)
	case "usdm":
		err = c.futures(ctx, &r)
	default:
		err = fmt.Errorf("unsupported wallet")
	}
	if err != nil {
		r.Complete = false
		return r.Result, holdingrequest.InvalidData(ctx, err)
	}
	// 分页或重试可能跨过北京时间零点，数量观察使用读取完毕的时刻。
	r.ObservedAt = now().UTC()
	if c.QuantityOnly {
		return r.Result, nil
	}
	for j := range r.Items {
		i := &r.Items[j]
		if r.blocked[i.Key] || i.Quantity.IsZero() {
			continue
		}
		quote, ok := c.Prices.Resolve(i.Asset, i.Class, r.ObservedAt)
		if i.Symbol != nil {
			quote, ok = c.equityQuote(ctx, *i.Symbol, r.ObservedAt)
		}
		if ok {
			i.Price = &quote.Price
			r.Quotes[i.Key] = quote
		} else {
			r.MissingPrice(i.Asset)
		}
	}
	return r.Result, nil
}

func (r *observation) item(wallet, key, asset, class, qty string) error {
	if key == "" || asset == "" {
		return fmt.Errorf("missing holding identity")
	}
	n, err := decimal.NewFromString(qty)
	if err != nil {
		return fmt.Errorf("invalid %s quantity", wallet)
	}
	if n.IsZero() {
		return nil
	}
	r.Items = append(r.Items, holdings.Item{Wallet: wallet, Key: key, Asset: asset, Class: class, Quantity: n})
	return nil
}
func (r *observation) block(key, reason string) {
	r.blocked[key] = true
	r.MarkIncomplete(reason)
	if r.Components[key] == nil {
		r.Components[key] = map[string]string{}
	}
	r.Components[key]["valuationBlockedReason"] = reason
}
func num(s string) (decimal.Decimal, error) {
	if s == "" {
		return decimal.Zero, nil
	}
	return decimal.NewFromString(s)
}
func add(a, b string) (string, error) {
	x, e := decimal.NewFromString(a)
	if e != nil {
		return "", e
	}
	y, e := decimal.NewFromString(b)
	return x.Add(y).String(), e
}
func (c Collector) spot(ctx context.Context, r *observation) error {
	var body struct {
		Balances *[]struct{ Asset, Free, Locked string }
	}
	if e := c.Client.Do(ctx, "GET", "/api/v3/account", nil, &body); e != nil {
		return e
	}
	if body.Balances == nil {
		return fmt.Errorf("spot balances missing")
	}
	// 普通现货余额先参与双向核对，再从返回的持仓中排除忽略币。
	defer func() {
		r.Items = slices.DeleteFunc(r.Items, func(item holdings.Item) bool {
			return slices.Contains(c.IgnoredAssets, item.Asset)
		})
	}()
	for _, b := range *body.Balances {
		q, e := add(b.Free, b.Locked)
		if e != nil {
			return e
		}
		if e = r.item("spot", b.Asset, b.Asset, "other", q); e != nil {
			return e
		}
		if !slices.Contains(c.IgnoredAssets, b.Asset) {
			r.Components[b.Asset] = map[string]string{"free": b.Free, "locked": b.Locked}
		}
	}
	c.reconcileSpotEarn(ctx, r)
	return nil
}

// positionID 不经过 float64，保留交易所的长整数原文。
type positionID string

func (p *positionID) UnmarshalJSON(raw []byte) error {
	var value string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
	} else {
		value = string(raw)
	}
	if !regexp.MustCompile(`^[0-9]+$`).MatchString(value) {
		return fmt.Errorf("invalid position ID")
	}
	*p = positionID(value)
	return nil
}

type fundingRow struct{ Asset, Free, Locked, Freeze, Withdrawing string }

// SKHYV 是 SK 海力士 ADR 发行时的临时代码，2026-07-13 起交易代码为 SKHY。
func normalizeFundingEquity(rows []fundingRow) error {
	seen := false
	for i, row := range rows {
		switch row.Asset {
		case "EQ_SKHYV", "EQ_SKHY":
			if seen {
				return fmt.Errorf("ambiguous SKHY funding balance")
			}
			rows[i].Asset = "EQ_SKHY"
			seen = true
		}
	}
	return nil
}

func (c Collector) funding(ctx context.Context, r *observation) error {
	var rows []fundingRow
	if e := c.Client.Do(ctx, "POST", "/sapi/v1/asset/get-funding-asset", nil, &rows); e != nil {
		return e
	}
	if err := normalizeFundingEquity(rows); err != nil {
		return err
	}
	tokens := map[string]bool{}
	for code, yes := range c.BStocks {
		tokens[code] = yes
	}
	var tokenRows []struct{ AssetCode string }
	if e := c.Client.Do(ctx, "GET", "/sapi/v1/equity/market/tokenized-assets", nil, &tokenRows); e == nil {
		for _, row := range tokenRows {
			if row.AssetCode != "" {
				tokens[row.AssetCode] = true
			}
		}
	} else {
		r.MarkIncomplete("bStocks目录不可用，资产映射待核对")
	}
	var wallets []struct {
		WalletName    string
		AssetBalances *[]fundingRow
	}
	if e := c.Client.Do(ctx, "GET", "/sapi/v1/asset/wallet/balance", url.Values{"needBalanceDetail": {"true"}}, &wallets); e != nil {
		return e
	}
	var directory struct{ Symbols []struct{ Symbol string } }
	if e := c.Client.Do(ctx, "GET", "/sapi/v1/equity/market/exchangeInfo", nil, &directory); e != nil {
		r.MarkIncomplete("股票目录读取失败")
	}
	known := map[string]bool{}
	for _, s := range directory.Symbols {
		symbol := s.Symbol
		if symbol == "SKHYV" {
			symbol = "SKHY"
		}
		known[symbol] = true
	}
	stocks := map[string]string{}
	found := false
	for _, w := range wallets {
		if w.WalletName != "Funding" {
			continue
		}
		if w.AssetBalances == nil {
			break
		}
		found = true
		if err := normalizeFundingEquity(*w.AssetBalances); err != nil {
			return err
		}
		for _, a := range *w.AssetBalances {
			if slices.Contains(c.IgnoredAssets, a.Asset) {
				continue
			}
			if strings.HasPrefix(a.Asset, "EQ_") {
				q, e := add(a.Free, a.Locked)
				if e != nil {
					return e
				}
				stocks[a.Asset] = q
				if a.Freeze == "" || a.Withdrawing == "" {
					r.block(a.Asset, "股票冻结或在途字段缺失")
				}
				for _, v := range []string{a.Freeze, a.Withdrawing} {
					n, e := num(v)
					if e != nil {
						return e
					}
					if !n.IsZero() {
						r.block(a.Asset, a.Asset+" 股票冻结或在途待对账")
					}
				}
			}
		}
	}
	if !found {
		r.MarkIncomplete("资金钱包未返回股票明细")
	}
	for _, b := range rows {
		if slices.Contains(c.IgnoredAssets, b.Asset) {
			continue
		}
		q, e := add(b.Free, b.Locked)
		if e != nil {
			return e
		}
		if r.Components[b.Asset] == nil {
			r.Components[b.Asset] = map[string]string{}
		}
		r.Components[b.Asset]["free"] = b.Free
		r.Components[b.Asset]["locked"] = b.Locked
		r.Components[b.Asset]["freeze"] = b.Freeze
		r.Components[b.Asset]["withdrawing"] = b.Withdrawing
		if b.Freeze == "" || b.Withdrawing == "" {
			r.block(b.Asset, "资金冻结或在途字段缺失")
		}
		for _, v := range []string{b.Freeze, b.Withdrawing} {
			n, e := num(v)
			if e != nil {
				return e
			}
			if !n.IsZero() {
				r.block(b.Asset, b.Asset+" 冻结或在途余额待对账")
			}
		}
		if stock, ok := stocks[b.Asset]; ok {
			a, e := num(stock)
			if e != nil {
				return e
			}
			otherQuantity, e := num(q)
			if e != nil {
				return e
			}
			if !a.Equal(otherQuantity) {
				r.block(b.Asset, "股票双来源数量不一致")
			}
			continue
		}
		if tokens[b.Asset] {
			r.MarkIncomplete(b.Asset + " bStocks 待验证")
		}
		if strings.HasPrefix(b.Asset, "EQ_") {
			r.block(b.Asset, b.Asset+" 股票钱包归属待核对")
		}
		if e = r.item("funding", b.Asset, b.Asset, "other", q); e != nil {
			return e
		}
	}
	for asset, q := range stocks {
		symbol := strings.TrimPrefix(asset, "EQ_")
		class := "other"
		if known[symbol] {
			class = "us_equity"
		} else {
			r.block(asset, asset+" 股票目录不匹配")
		}
		if e := r.item("funding", asset, asset, class, q); e != nil {
			return e
		}
		if class == "us_equity" && len(r.Items) > 0 && r.Items[len(r.Items)-1].Key == asset {
			r.Items[len(r.Items)-1].Symbol = &symbol
		}
	}
	return nil
}
func (c Collector) earn(ctx context.Context, r *observation) error {
	for _, kind := range []string{"flexible", "locked"} {
		expectedTotal := -1
		count := 0
		seen := map[string]bool{}
		for page := 1; page <= 10000; page++ {
			var body struct {
				Rows *[]struct {
					ProductID                                                          string     `json:"productId"`
					PositionID                                                         positionID `json:"positionId"`
					Asset, TotalAmount, Amount, Status, CollateralAmount, RedeemingAmt string
				}
				Total *int
			}
			if e := c.Client.Do(ctx, "GET", "/sapi/v1/simple-earn/"+kind+"/position", url.Values{"current": {fmt.Sprint(page)}, "size": {"100"}}, &body); e != nil {
				return e
			}
			if body.Total == nil || *body.Total < 0 {
				return fmt.Errorf("earn total missing or invalid")
			}
			if expectedTotal < 0 {
				expectedTotal = *body.Total
			} else if expectedTotal != *body.Total {
				return fmt.Errorf("earn total changed during pagination")
			}
			if body.Rows == nil {
				return fmt.Errorf("earn rows missing")
			}
			for _, row := range *body.Rows {
				key, q := kind+":"+row.ProductID, row.TotalAmount
				if kind == "locked" {
					key, q = kind+":"+string(row.PositionID), row.Amount
				}
				if key == kind+":" {
					return fmt.Errorf("earn position identity missing")
				}
				if seen[key] {
					return fmt.Errorf("earn duplicate position")
				}
				seen[key] = true
				if slices.Contains(c.IgnoredAssets, row.Asset) {
					continue
				}
				if kind == "locked" && row.Status != "HOLDING" {
					r.block(key, "定期非持有状态待对账")
				}
				for _, v := range []string{row.CollateralAmount, row.RedeemingAmt} {
					n, e := num(v)
					if e != nil {
						return e
					}
					if !n.IsZero() {
						r.block(key, "赚币赎回或抵押归属待对账")
					}
				}
				if e := r.item("earn", key, row.Asset, "other", q); e != nil {
					return e
				}
				if r.Components[key] == nil {
					r.Components[key] = map[string]string{}
				}
				r.Components[key]["product"] = kind
				r.Components[key]["status"] = row.Status
				r.Components[key]["collateralAmount"] = row.CollateralAmount
				r.Components[key]["redeemingAmt"] = row.RedeemingAmt
			}
			count += len(*body.Rows)
			if count > *body.Total {
				return fmt.Errorf("earn rows exceed total")
			}
			if count == *body.Total {
				break
			}
			if len(*body.Rows) == 0 || page == 10000 {
				return fmt.Errorf("earn incomplete pagination")
			}
		}
	}
	return nil
}
func (c Collector) futures(ctx context.Context, r *observation) error {
	var config struct {
		MultiAssetsMargin *bool
		PortfolioMargin   bool
		AccountType       string
	}
	if e := c.Client.Do(ctx, "GET", "/fapi/v1/accountConfig", nil, &config); e != nil {
		return e
	}
	if config.PortfolioMargin || strings.Contains(strings.ToUpper(config.AccountType), "PORTFOLIO") {
		r.Mode = "out_of_scope"
		return fmt.Errorf("portfolio margin account is out of scope")
	}
	if config.MultiAssetsMargin == nil {
		r.Mode = "unknown"
		return fmt.Errorf("futures mode unsupported or unknown")
	}
	var body struct {
		TotalMarginBalance string
		Assets             *[]struct{ Asset, MarginBalance string }
	}
	if e := c.Client.Do(ctx, "GET", "/fapi/v3/account", nil, &body); e != nil {
		return e
	}
	if *config.MultiAssetsMargin {
		r.Mode = "multi_assets"
		if e := r.item("usdm", "USD", "USD", "other", body.TotalMarginBalance); e != nil {
			return e
		}
	} else {
		r.Mode = "single_asset"
		if body.Assets == nil {
			return fmt.Errorf("futures assets missing")
		}
		for _, a := range *body.Assets {
			if slices.Contains(c.IgnoredAssets, a.Asset) {
				continue
			}
			if e := r.item("usdm", a.Asset, a.Asset, "other", a.MarginBalance); e != nil {
				return e
			}
		}
	}
	var positions []struct{ Symbol, PositionSide, PositionAmt, MarginAsset, EntryPrice, MarkPrice, UnRealizedProfit, Notional string }
	if e := c.Client.Do(ctx, "GET", "/fapi/v3/positionRisk", nil, &positions); e != nil {
		return e
	}
	for _, p := range positions {
		r.Positions = append(r.Positions, Position{Symbol: p.Symbol, Side: p.PositionSide, Quantity: p.PositionAmt, MarginAsset: p.MarginAsset, EntryPrice: p.EntryPrice, MarkPrice: p.MarkPrice, Unrealized: p.UnRealizedProfit, Notional: p.Notional})
	}
	return nil
}

// equityQuote 要求已验证的市场日历；目录 tradability 不代表现在正在交易。
func (c Collector) equityQuote(ctx context.Context, symbol string, at time.Time) (Quote, bool) {
	if c.EquityQuotes != nil && c.MarketOpen == nil {
		// 钱包请求可能排队跨过开盘或收盘，整批按快照时点选择长桥行情。
		snapshotAt := at
		if !c.SnapshotAt.IsZero() && c.SnapshotAt.Before(snapshotAt) {
			snapshotAt = c.SnapshotAt
		}
		return c.EquityQuotes.Quote(ctx, symbol, snapshotAt)
	}
	open := false
	if c.MarketOpen != nil {
		var err error
		open, err = c.MarketOpen(ctx, symbol, at)
		if err != nil {
			return Quote{}, false
		}
	}
	if !open {
		if c.EquityCloses != nil {
			// 钱包请求可能排队跨过收盘，整批按快照时点选择日 K。
			if !c.SnapshotAt.IsZero() && c.SnapshotAt.Before(at) {
				at = c.SnapshotAt
			}
			return c.EquityCloses.CloseQuote(ctx, symbol, at)
		}
		q, ok := c.Prices.Resolve(symbol, "us_equity", at)
		return q, ok && (c.MarketOpen == nil || q.VerifiedClose)
	}
	var body struct{ Symbol, BidPrice, AskPrice string }
	if err := c.Client.Do(ctx, "GET", "/sapi/v1/equity/market/quote", url.Values{"symbol": {symbol}}, &body); err != nil || body.Symbol != symbol {
		return Quote{}, false
	}
	bid, err := decimal.NewFromString(body.BidPrice)
	if err != nil {
		return Quote{}, false
	}
	ask, err := decimal.NewFromString(body.AskPrice)
	if err != nil {
		return Quote{}, false
	}
	q, ok := EquityMidpoint(bid, ask, at, "binance-equity-quote")
	q.MarketOpen = true
	return q, ok
}
