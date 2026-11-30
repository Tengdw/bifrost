package okx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/holdings"
	"bifrost/internal/okxapi"
)

func TestSplitTransferKeepsOneValuationAndExcludesOverlappingSubtotal(t *testing.T) {
	scopes := []string{"funding", "trading", "earn"}
	for i, from := range scopes {
		to, remaining := scopes[(i+1)%len(scopes)], scopes[(i+2)%len(scopes)]
		t.Run(from+" to "+to, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at := time.Now()
				// The transfer is below the 1% price-difference tolerance on either scope.
				const total = "2100000"
				before := map[string]string{from: "1000000", to: "1000000", remaining: "100000"}
				after := map[string]string{from: "995000", to: "1005000", remaining: "100000"}
				beforeParts, _ := json.Marshal(before)
				afterParts, _ := json.Marshal(after)
				balances := map[string]string{from: before[from], to: after[to], remaining: before[remaining]}
				c := fixtureCollector(t, okxBalanceFixtures(balances))
				baseClient := c.Client
				c.Now = time.Now
				c.AccountID, c.BatchAt, c.Valuations = "transfer-account", at, &ValuationCache{}
				calls := 0
				c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
					if path != assetValuationPath {
						return baseClient.Get(ctx, credentials, path, query, out)
					}
					calls++
					if time.Since(at) >= time.Second {
						return json.Unmarshal([]byte(reportedPartsAt(time.Now(), total, string(afterParts))), out)
					}
					return json.Unmarshal([]byte(reportedPartsAt(at, total, string(beforeParts))), out)
				})
				snapshot := holdings.Snapshot{ExpectedScopes: scopes, Wallets: scopes}
				for i, scope := range []string{from, to, remaining} {
					if i > 0 {
						time.Sleep(1100 * time.Millisecond)
					}
					r, err := c.Collect(t.Context(), scope, nil)
					if err != nil || len(r.Items) != 1 || r.Items[0].Quantity.String() != balances[scope] {
						t.Fatalf("%s result = %+v, err = %v", scope, r, err)
					}
					evidence := r.Components["okx:reconciliation"]
					if evidence["okxValuationAtMillis"] != strconv.FormatInt(at.UnixMilli(), 10) || evidence["okxWalletValueUsd"] != before[scope] {
						t.Fatalf("%s did not reconcile against the frozen valuation: %+v", scope, evidence)
					}
					if scope == to {
						if r.Complete || r.Items[0].Value() != nil || len(r.Quotes) != 0 || r.Components["USD"]["valuationBlockedReason"] == "" {
							t.Fatalf("%s included overlapping value: %+v", scope, r)
						}
					} else if !r.Complete || r.Items[0].Value() == nil {
						t.Fatalf("%s lost attributable value: %+v", scope, r)
					}
					snapshot.Items = append(snapshot.Items, r.Items...)
				}
				overview := holdings.Summarize(snapshot)
				if calls != 1 || overview.TotalUSD != nil || overview.Subtotal == nil || overview.Subtotal.String() != "1100000" {
					t.Fatalf("valuation calls = %d, total = %v, attributed subtotal = %v", calls, overview.TotalUSD, overview.Subtotal)
				}
			})
		})
	}
}

func TestInvalidAccountValuationBlocksAttributionInEveryScope(t *testing.T) {
	const validParts = `{"funding":"30","trading":"-20","earn":"10"}`
	tests := []struct{ name, total, parts, reason string }{
		{"absent classic", "20", validParts, ""},
		{"empty classic", "20", `{"funding":"30","trading":"-20","earn":"10","classic":""}`, ""},
		{"rounding at one cent", "20.01", validParts, ""},
		{"missing total", "", validParts, "OKX 账户总估值金额缺失或无效"},
		{"invalid total", "invalid", validParts, "OKX 账户总估值金额缺失或无效"},
		{"misaligned total", "20.02", validParts, "OKX 账户总估值与官方分项合计不一致"},
		{"missing trading part", "40", `{"funding":"30","earn":"10"}`, "OKX 账户分项估值金额缺失或无效"},
		{"empty funding part", "-10", `{"funding":"","trading":"-20","earn":"10"}`, "OKX 账户分项估值金额缺失或无效"},
		{"invalid classic", "20", `{"funding":"30","trading":"-20","earn":"10","classic":"invalid"}`, "OKX 账户分项估值金额缺失或无效"},
		{"negative earn", "0", `{"funding":"30","trading":"-20","earn":"-10"}`, "OKX 账户分项估值金额缺失或无效"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			balances := map[string]string{"funding": "30", "trading": "-20", "earn": "10"}
			fixtures := okxBalanceFixtures(balances)
			fixtures[assetValuationPath] = reportedPartsAt(observedAt, tc.total, tc.parts)
			c := fixtureCollector(t, fixtures)
			for _, scope := range []string{"funding", "trading", "earn"} {
				r, err := c.Collect(t.Context(), scope, nil)
				complete := tc.reason == ""
				if err != nil || len(r.Items) != 1 || r.Complete != complete || (r.Items[0].Value() != nil) != complete ||
					r.Items[0].Quantity.String() != balances[scope] || !complete && !slices.Contains(r.Reasons, tc.reason) {
					t.Fatalf("%s result = %+v, err = %v", scope, r, err)
				}
			}
		})
	}
}

func TestClassicPartContributesToOfficialTotalAndLeavesCoverageGap(t *testing.T) {
	fixtures := okxBalanceFixtures(map[string]string{"funding": "30", "trading": "20", "earn": "10"})
	fixtures[assetValuationPath] = reportedPartsAt(observedAt, "65", `{"funding":"30","trading":"20","earn":"10","classic":"5"}`)
	c := fixtureCollector(t, fixtures)
	r, err := c.Collect(t.Context(), "funding", nil)
	evidence := r.Components["okx:reconciliation"]
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Value() == nil || r.Items[0].Value().String() != "30" ||
		evidence["okxClassicValueUsd"] != "5" || evidence["okxAccountPartsUsd"] != "65" ||
		!slices.Contains(r.Reasons, "OKX 旧账户分项存在未覆盖的资产") {
		t.Fatalf("funding result = %+v, err = %v", r, err)
	}
}

func TestScopeCoverageShortfallKeepsAttributedValue(t *testing.T) {
	fixtures := okxBalanceFixtures(map[string]string{"funding": "3", "trading": "2", "earn": "1"})
	fixtures[assetValuationPath] = reportedPartsAt(observedAt, "60", `{"funding":"30","trading":"20","earn":"10"}`)
	c := fixtureCollector(t, fixtures)
	for scope, reason := range map[string]string{
		"funding": "资金余额不足以解释 OKX 资金账户分项估值",
		"trading": "交易账户总净权益不足以解释 OKX 交易分项估值",
		"earn":    "活期简单赚币无法解释 OKX 金融账户分项估值",
	} {
		r, err := c.Collect(t.Context(), scope, nil)
		if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Value() == nil || !slices.Contains(r.Reasons, reason) {
			t.Fatalf("%s result = %+v, err = %v", scope, r, err)
		}
	}
}

func TestTradingPerCurrencyOverageIsExcludedWhenTotalEqMatches(t *testing.T) {
	c := fixtureCollector(t, map[string]string{
		tradingPath:        `[{"totalEq":"20","details":[{"ccy":"USD","eq":"50","eqUsd":"50"}]}]`,
		assetValuationPath: reportedAt(observedAt, "trading", "20"),
		accountConfigPath:  `[{"uid":"42","perm":"read_only","acctLv":"2","posMode":"net_mode"}]`,
		positionsPath:      `[]`,
	})
	r, err := c.Collect(t.Context(), "trading", nil)
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Value() != nil ||
		!slices.Contains(r.Reasons, "交易净权益超出 OKX 交易分项估值，归属待核对") {
		t.Fatalf("trading result = %+v, err = %v", r, err)
	}
}

func TestValuationFailureIsFrozenAcrossScopes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := fixtureCollector(t, okxBalanceFixtures(map[string]string{"funding": "30", "trading": "20", "earn": "10"}))
		c.AccountID, c.BatchAt, c.Valuations = "failed-valuation-account", observedAt, &ValuationCache{}
		baseClient := c.Client
		calls := 0
		c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
			if path == assetValuationPath {
				calls++
				return errors.New("synthetic valuation request failure")
			}
			return baseClient.Get(ctx, credentials, path, query, out)
		})
		for _, scope := range []string{"funding", "trading", "earn"} {
			r, err := c.Collect(t.Context(), scope, nil)
			if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Value() != nil ||
				!slices.Contains(r.Reasons, "OKX 账户分项估值不可用") {
				t.Fatalf("%s result = %+v, err = %v", scope, r, err)
			}
			time.Sleep(1100 * time.Millisecond)
		}
		if calls != 1 {
			t.Fatalf("valuation calls = %d, want 1", calls)
		}
	})
}

func okxBalanceFixtures(balances map[string]string) map[string]string {
	return map[string]string{
		fundingPath:       fmt.Sprintf(`[{"ccy":"USD","bal":%[1]q,"availBal":%[1]q,"frozenBal":"0"}]`, balances["funding"]),
		tradingPath:       fmt.Sprintf(`[{"totalEq":%[1]q,"details":[{"ccy":"USD","eq":%[1]q,"eqUsd":%[1]q}]}]`, balances["trading"]),
		earnPath:          fmt.Sprintf(`[{"ccy":"USD","amt":%[1]q,"loanAmt":%[1]q,"pendingAmt":"0"}]`, balances["earn"]),
		accountConfigPath: `[{"uid":"42","perm":"read_only","acctLv":"2","posMode":"net_mode"}]`,
		positionsPath:     `[]`,
	}
}
