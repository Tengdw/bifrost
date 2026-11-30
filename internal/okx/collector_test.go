package okx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/okxapi"

	"github.com/shopspring/decimal"
)

type fixtureReader func(context.Context, okxapi.Credentials, string, url.Values, any) error

func (f fixtureReader) Get(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
	return f(ctx, credentials, path, query, out)
}

var observedAt = time.Date(2026, 2, 7, 1, 2, 3, 0, time.UTC)

const (
	accountConfigPath = okxapi.AccountConfig
	readOnlyConfig    = `[{"uid":"42","perm":"read_only"}]`
)

func fixtureCollector(t *testing.T, data map[string]string) Collector {
	t.Helper()
	return Collector{
		Now: func() time.Time { return observedAt },
		Client: fixtureReader(func(_ context.Context, _ okxapi.Credentials, path string, query url.Values, out any) error {
			if path == okxapi.AssetBillsHistory {
				return json.Unmarshal([]byte(`[]`), out)
			}
			if path == assetValuationPath && query.Encode() != "ccy=USD" || path != assetValuationPath && len(query) != 0 {
				t.Errorf("unexpected query for %s: %v", path, query)
			}
			body, ok := data[path]
			if !ok {
				return errors.New("synthetic request failure")
			}
			return json.Unmarshal([]byte(body), out)
		}),
	}
}

func reportedAt(at time.Time, wallet, value string) string {
	parts := map[string]string{"funding": "0", "trading": "0", "earn": "0"}
	parts[wallet] = value
	details, _ := json.Marshal(parts)
	return reportedPartsAt(at, value, string(details))
}

func reportedPartsAt(at time.Time, total, details string) string {
	return fmt.Sprintf(`[{"ts":"%d","totalBal":%q,"details":%s}]`, at.UnixMilli(), total, details)
}

func testBook() *collection.PriceBook {
	at := observedAt.Add(-time.Second)
	fx := collection.Quote{Price: decimal.RequireFromString("0.99"), Source: "synthetic USDT/USD", PricedAt: at}
	btc := collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic BTC/USDT", PricedAt: at}
	return collection.FreezeStablePrices(map[string]collection.Quote{"BTC": btc}, nil, &fx, nil)
}

func TestCollectionRequiresReadOnlyKey(t *testing.T) {
	authError := &okxapi.APIError{StatusCode: 401, Code: "50111"}
	tests := []struct {
		name, config string
		requestErr   error
		wantErr      error
	}{
		{name: "trade", config: `[{"perm":"read_only,trade"}]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "withdraw", config: `[{"perm":"withdraw"}]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "read and withdraw", config: `[{"perm":"withdraw,read_only"}]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "missing permission", config: `[{"uid":"42"}]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "empty config", config: `[]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "ambiguous config", config: `[{"perm":"read_only"},{"perm":"read_only"}]`, wantErr: okxapi.ErrReadOnlyRequired},
		{name: "API error", requestErr: authError, wantErr: authError},
	}
	for _, wallet := range []string{"funding", "trading", "earn"} {
		for _, tc := range tests {
			t.Run(wallet+"/"+tc.name, func(t *testing.T) {
				var requests []string
				c := Collector{Client: fixtureReader(func(_ context.Context, _ okxapi.Credentials, path string, _ url.Values, out any) error {
					requests = append(requests, path)
					if path != accountConfigPath {
						return fmt.Errorf("unexpected request to %s", path)
					}
					if tc.requestErr != nil {
						return tc.requestErr
					}
					return json.Unmarshal([]byte(tc.config), out)
				})}
				_, err := c.Collect(t.Context(), wallet, nil)
				if !errors.Is(err, tc.wantErr) || !slices.Equal(requests, []string{accountConfigPath}) {
					t.Fatalf("requests = %v, error = %v, want only account config and %v", requests, err, tc.wantErr)
				}
			})
		}
	}
}

func TestCollectionRechecksSameKeyAfterPermissionChange(t *testing.T) {
	fixtures := map[string]string{
		accountConfigPath:  readOnlyConfig,
		fundingPath:        `[]`,
		assetValuationPath: reportedAt(observedAt, "funding", "0"),
	}
	c := fixtureCollector(t, fixtures)
	if r, err := c.Collect(t.Context(), "funding", nil); err != nil || !r.Complete {
		t.Fatalf("initial funding collection = %+v, err = %v", r, err)
	}
	fixtures[accountConfigPath] = `[{"uid":"42","perm":"read_only,trade"}]`
	if _, err := c.Collect(t.Context(), "funding", nil); !errors.Is(err, okxapi.ErrReadOnlyRequired) {
		t.Fatalf("funding after permission change = %v, want %v", err, okxapi.ErrReadOnlyRequired)
	}
}

func TestFundingUsesTotalWithFrozenBalanceAndActualFX(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		accountConfigPath:  readOnlyConfig,
		fundingPath:        `[{"ccy":"USDT","bal":"10","availBal":"7","frozenBal":"3"}]`,
		assetValuationPath: reportedAt(observedAt, "funding", "10"),
	})
	r, err := c.Collect(t.Context(), "funding", testBook())
	if err != nil || !r.Complete || len(r.Items) != 1 {
		t.Fatalf("funding result = %+v, err = %v", r, err)
	}
	item := r.Items[0]
	if item.Quantity.String() != "10" || item.Value().String() != "9.9" ||
		r.Components["USDT"]["frozenBal"] != "3" || r.Quotes["USDT"].Source != "synthetic USDT/USD" {
		t.Fatalf("funding item = %+v, components = %+v, quotes = %+v", item, r.Components, r.Quotes)
	}
}

func TestTradingRetainsNegativeEquityAndSeparatePositions(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		tradingPath: `[{"totalEq":"40.000","details":[
			{"ccy":"USDT","eq":"50","eqUsd":"50.00","cashBal":"61","upl":"-11","isoEq":"3"},
			{"ccy":"BTC","eq":"-0.1","eqUsd":"-10.00","liab":"0.1"}
		]}]`,
		accountConfigPath:  `[{"acctLv":"3","posMode":"net_mode","perm":"read_only"}]`,
		assetValuationPath: reportedAt(observedAt, "trading", "40"),
		positionsPath: `[
			{"instId":"BTC-USDT-SWAP","instType":"SWAP","posId":"1752810569801498626","posSide":"net","pos":"-4","mgnMode":"cross","ccy":"USDT","upl":"-11","notionalUsd":"400"},
			{"instId":"BTC-USDT-SWAP","instType":"SWAP","posId":"1752810569801498627","posSide":"net","pos":"3","mgnMode":"isolated","ccy":"USDT","markPx":"99.9","notionalUsd":"unavailable"},
			{"instId":"BTC-USDT","instType":"MARGIN","posId":"3","posSide":"net","pos":"0.2","mgnMode":"cross","ccy":"USDT","posCcy":"USDT"},
			{"instId":"BTC-USDT","instType":"MARGIN","posId":"5","posSide":"net","pos":"0.2","mgnMode":"cross","ccy":"BTC","posCcy":"BTC"},
			{"instId":"BTC-USDT-SWAP","instType":"SWAP","posId":"4","posSide":"net","pos":"0","mgnMode":"isolated","ccy":"USDT"}
		]`,
	})
	baseClient := c.Client
	var requests []string
	c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
		if path == accountConfigPath || path == tradingPath {
			requests = append(requests, path)
		}
		return baseClient.Get(ctx, credentials, path, query, out)
	})
	r, err := c.Collect(t.Context(), "trading", testBook())
	if err != nil || !r.Complete || len(r.Items) != 2 || len(r.Positions) != 4 || r.PositionReason != "" {
		t.Fatalf("trading result = %+v, err = %v", r, err)
	}
	if r.Items[0].Value() == nil || r.Items[1].Value() == nil || r.Items[1].Quantity.String() != "-0.1" ||
		r.Items[0].Value().Add(*r.Items[1].Value()).String() != "39.6" ||
		r.Mode != "3" || r.Components["okx:reconciliation"]["okxPositionMode"] != "net_mode" ||
		r.Components["okx:reconciliation"]["okxTotalEqUsd"] != "40.000" ||
		r.Components["USDT"]["eqUsd"] != "50.00" || r.Components["BTC"]["eqUsd"] != "-10.00" {
		t.Fatalf("trading equity = %+v, reconciliation = %+v", r.Items, r.Components)
	}
	if !slices.Equal(requests, []string{accountConfigPath, tradingPath}) {
		t.Fatalf("trading requests = %v, want one account config before the balance request", requests)
	}
	p := r.Positions[0]
	if p.PositionID != "1752810569801498626" || p.Quantity != "-4" || p.QuantityUnit != "contracts" ||
		p.MarginMode != "cross" || p.EntryPrice != "" || p.MarkPrice != "" || p.Unrealized != "-11" || p.Notional != "400" ||
		r.Positions[1].MarginMode != "isolated" || r.Positions[1].Unrealized != "" || r.Positions[1].Notional != "" {
		t.Fatalf("positions = %+v", r.Positions)
	}
	short, long := r.Positions[2], r.Positions[3]
	if short.Side != "short" || long.Side != "long" || short.Quantity != "0.2" || long.Quantity != "0.2" ||
		short.QuantityUnit != "BTC" || long.QuantityUnit != "BTC" {
		t.Fatalf("net margin sides or units are incorrect: short = %+v, long = %+v", short, long)
	}
}

func TestTradingPositionsFailureKeepsEquityComplete(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		tradingPath:        `[{"totalEq":"20","details":[{"ccy":"USD","eq":"20","eqUsd":"20"}]}]`,
		accountConfigPath:  `[{"acctLv":"2","posMode":"long_short_mode","perm":"read_only"}]`,
		assetValuationPath: reportedAt(observedAt, "trading", "20"),
	})
	r, err := c.Collect(t.Context(), "trading", nil)
	if err != nil || !r.Complete || r.PositionReason == "" || len(r.Positions) != 0 || r.Items[0].Value().String() != "20" {
		t.Fatalf("trading result = %+v, err = %v", r, err)
	}
}

func TestTradingPositionsTimeoutPreservesBatchEligibility(t *testing.T) {
	tests := []struct {
		name       string
		remaining  time.Duration
		wantBudget time.Duration
	}{
		{"independent request budget", 15 * time.Second, 5 * time.Second},
		{"headroom near batch deadline", 1500 * time.Millisecond, 500 * time.Millisecond},
		{"skip within deadline headroom", 500 * time.Millisecond, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := fixtureCollector(t, map[string]string{
					tradingPath:        `[{"totalEq":"20","details":[{"ccy":"USD","eq":"20","eqUsd":"20"}]}]`,
					accountConfigPath:  `[{"acctLv":"2","posMode":"net_mode","perm":"read_only"}]`,
					assetValuationPath: reportedAt(observedAt, "trading", "20"),
				})
				baseClient := c.Client
				positionCalls := 0
				c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
					if path != positionsPath {
						return baseClient.Get(ctx, credentials, path, query, out)
					}
					positionCalls++
					<-ctx.Done()
					return ctx.Err()
				})
				started := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), tc.remaining)
				defer cancel()
				r, err := c.Collect(ctx, "trading", nil)
				if err != nil || ctx.Err() != nil || !r.Complete || r.PositionReason == "" || len(r.Positions) != 0 ||
					len(r.Items) != 1 || r.Items[0].Value() == nil || r.Items[0].Value().String() != "20" {
					t.Fatalf("trading result = %+v, error = %v, batch error = %v", r, err, ctx.Err())
				}
				if elapsed := time.Since(started); elapsed != tc.wantBudget || (positionCalls == 1) != (tc.wantBudget > 0) {
					t.Fatalf("positions used %s with %d calls, want budget %s", elapsed, positionCalls, tc.wantBudget)
				}
			})
		})
	}
}

func TestTradingUSDReferencesDoNotChangeNetEquity(t *testing.T) {
	for _, tc := range []struct {
		name, balance, total, row string
	}{
		{"different and opposite sign", `[{"totalEq":"999.00","details":[{"ccy":"USDT","eq":"20","eqUsd":"-77.000"}]}]`, "999.00", "-77.000"},
		{"missing", `[{"details":[{"ccy":"USDT","eq":"20"}]}]`, "", ""},
		{"malformed", `[{"totalEq":"unknown","details":[{"ccy":"USDT","eq":"20","eqUsd":"not-provided"}]}]`, "unknown", "not-provided"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixtureCollector(t, map[string]string{
				tradingPath:        tc.balance,
				accountConfigPath:  `[{"acctLv":"2","posMode":"net_mode","perm":"read_only"}]`,
				assetValuationPath: reportedAt(observedAt, "trading", "1"),
				positionsPath:      `[]`,
			})
			r, err := c.Collect(t.Context(), "trading", testBook())
			if err != nil || !r.Complete || len(r.Reasons) != 0 || len(r.Items) != 1 ||
				r.Items[0].Quantity.String() != "20" || r.Items[0].Value() == nil || r.Items[0].Value().String() != "19.8" {
				t.Fatalf("trading result = %+v, err = %v", r, err)
			}
			evidence := r.Components["okx:reconciliation"]
			assertValuationReference(t, evidence, "1", "1", fmt.Sprint(observedAt.UnixMilli()))
			if evidence["okxTotalEqUsd"] != tc.total || r.Components["USDT"]["eqUsd"] != tc.row {
				t.Fatalf("raw trading references = %v / %v", evidence, r.Components["USDT"])
			}
		})
	}
}

func TestTradingMissingQuantityAndInvalidModesKeepKnownEquity(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		tradingPath:        `[{"totalEq":"40","details":[{"ccy":"USD","eq":"20","eqUsd":"20"},{"ccy":"USDT","eqUsd":"20"}]}]`,
		accountConfigPath:  `[{"acctLv":"unknown","posMode":"unknown","perm":"read_only"}]`,
		assetValuationPath: reportedAt(observedAt, "trading", "40"),
		positionsPath:      `[]`,
	})
	r, err := c.Collect(t.Context(), "trading", nil)
	if err != nil || r.Complete || r.QuantityComplete == nil || *r.QuantityComplete || r.PositionReason != "" ||
		len(r.Items) != 1 || r.Items[0].Value() == nil || r.Items[0].Value().String() != "20" ||
		!slices.Equal(r.Reasons, []string{"USDT 交易净权益数量不可用", "OKX 交易账户模式待核对", "OKX 交易仓位模式待核对"}) {
		t.Fatalf("trading result = %+v, err = %v", r, err)
	}
}

func TestFlexibleEarnKeepsReportedBalanceAndDetails(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		accountConfigPath:  readOnlyConfig,
		earnPath:           `[{"ccy":"USDT","amt":"8","loanAmt":"6","pendingAmt":"1.9999","earnings":"0.2"}]`,
		assetValuationPath: reportedAt(observedAt, "earn", "0"),
	})
	r, err := c.Collect(t.Context(), "earn", testBook())
	if err != nil || !r.Complete || len(r.Reasons) != 0 || len(r.Items) != 1 || r.Items[0].Quantity.String() != "8" ||
		r.Items[0].Value() == nil || r.Items[0].Value().String() != "7.92" {
		t.Fatalf("earn result = %+v, err = %v", r, err)
	}
	if details := r.Components["USDT"]; details["loanAmt"] != "6" || details["pendingAmt"] != "1.9999" || details["earnings"] != "0.2" {
		t.Fatalf("earn balance details = %v", details)
	}
}

func TestEmptyAndUnpricedBalances(t *testing.T) {
	tests := []struct {
		name, data, reported string
		complete             bool
		count                int
		reasons              []string
	}{
		{"confirmed empty", `[]`, reportedAt(observedAt, "funding", "0"), true, 0, []string{}},
		{"unpriced", `[{"ccy":"OTHER","bal":"2","availBal":"2","frozenBal":"0"}]`, reportedAt(observedAt, "funding", "15"), false, 1, []string{"OTHER 缺少合格 USD 报价"}},
		{"unverified component", `[{"ccy":"USD","bal":"2","availBal":"0","frozenBal":"1"}]`, reportedAt(observedAt, "funding", "2"), false, 1, []string{"USD 资金总余额与可用、冻结余额无法核对"}},
		{"invalid native balance", `[{"ccy":"USD","bal":"?","availBal":"0","frozenBal":"0"}]`, reportedAt(observedAt, "funding", "15"), false, 0, []string{"USD 资金总余额不可用"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := fixtureCollector(t, map[string]string{accountConfigPath: readOnlyConfig, fundingPath: tc.data, assetValuationPath: tc.reported})
			r, err := c.Collect(t.Context(), "funding", nil)
			if err != nil || r.Complete != tc.complete || len(r.Items) != tc.count || !slices.Equal(r.Reasons, tc.reasons) {
				t.Fatalf("funding result = %+v, err = %v", r, err)
			}
			if tc.name == "unpriced" && (r.Items[0].Price != nil || len(r.Quotes) != 0) {
				t.Fatalf("OKX valuation took the place of missing common price: %+v", r)
			}
		})
	}
}

func TestValuationCacheSharesRequestsPerAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := fixtureCollector(t, nil)
		cache := &ValuationCache{}
		c.Valuations = cache
		c.AccountID = "account-a"
		c.BatchAt = observedAt
		started := make(chan struct{})
		release := make(chan struct{})
		var mu sync.Mutex
		calls := map[string]int{}
		var firstAccountCall time.Time
		c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, _ url.Values, out any) error {
			if path != assetValuationPath {
				t.Errorf("unexpected valuation path %s", path)
			}
			mu.Lock()
			calls[credentials.Region]++
			if credentials.Region == "us" {
				if calls[credentials.Region] == 1 {
					firstAccountCall = time.Now()
					close(started)
				} else if time.Since(firstAccountCall) < valuationRateLimit {
					t.Error("a new batch requested the same account before its rate limit window elapsed")
				}
			}
			mu.Unlock()
			if credentials.Region == "us" {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
				}
			}
			return json.Unmarshal([]byte(reportedAt(observedAt, "earn", "0")), out)
		})
		c.Credentials.Region = "us"
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		errs := make(chan error, 2)
		go func() { _, err := c.accountValuation(ctx); errs <- err }()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		go func() { _, err := c.accountValuation(ctx); errs <- err }()
		other := c
		other.AccountID, other.Credentials.Region = "account-b", "eu"
		if _, err := other.accountValuation(ctx); err != nil {
			t.Fatal(err)
		}
		close(release)
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		if calls["us"] != 1 || calls["eu"] != 1 {
			t.Fatalf("valuation requests = %v", calls)
		}
		nextBatch := c
		nextBatch.BatchAt = c.BatchAt.Add(time.Millisecond)
		if _, err := nextBatch.accountValuation(ctx); err != nil {
			t.Fatal(err)
		}
		if calls["us"] != 2 {
			t.Fatalf("new batch reused the prior batch's response: %v", calls)
		}
		if _, err := c.accountValuation(ctx); err != nil || calls["us"] != 2 {
			t.Fatalf("new batch displaced the prior batch's response: calls = %v, err = %v", calls, err)
		}
	})
}
