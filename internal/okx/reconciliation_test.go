package okx

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/okxapi"
)

func TestAccountValuationReferenceDoesNotChangeLocalHoldings(t *testing.T) {
	tests := []struct {
		name, response, total, at string
		parts                     map[string]string
	}{
		{
			name:     "reference values differ from local holdings and their own total",
			response: reportedPartsAt(observedAt, "1999.00", `{"funding":"000.20","trading":"200.00","earn":"-5.000","classic":"7"}`),
			total:    "1999.00",
			at:       strconv.FormatInt(observedAt.UnixMilli(), 10),
			parts:    map[string]string{"funding": "000.20", "trading": "200.00", "earn": "-5.000"},
		},
		{
			name:     "stale reference",
			response: reportedPartsAt(observedAt.Add(-10*time.Minute), "9", `{"funding":"1","trading":"2","earn":"6"}`),
			total:    "9",
			at:       strconv.FormatInt(observedAt.Add(-10*time.Minute).UnixMilli(), 10),
			parts:    map[string]string{"funding": "1", "trading": "2", "earn": "6"},
		},
		{
			name:     "partial and malformed reference fields",
			response: `[{"ts":"unknown","totalBal":"invalid","details":{"funding":"invalid","earn":"0.00"}}]`,
			total:    "invalid",
			at:       "unknown",
			parts:    map[string]string{"funding": "invalid", "earn": "0.00"},
		},
		{
			name:     "missing total and timestamp",
			response: `[{"details":{"funding":"8.0","trading":"9.0","earn":"6.0"}}]`,
			parts:    map[string]string{"funding": "8.0", "trading": "9.0", "earn": "6.0"},
		},
		{name: "empty response", response: `[]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			balances := map[string]string{"funding": "30", "trading": "-20", "earn": "10"}
			fixtures := okxBalanceFixtures(balances)
			fixtures[assetValuationPath] = tc.response
			c := fixtureCollector(t, fixtures)
			for _, scope := range []string{"funding", "trading", "earn"} {
				r, err := c.Collect(t.Context(), scope, nil)
				if err != nil || !r.Complete || len(r.Reasons) != 0 || !r.ObservedAt.Equal(observedAt) ||
					len(r.Items) != 1 || r.Items[0].Quantity.String() != balances[scope] ||
					r.Items[0].Value() == nil || r.Items[0].Value().String() != balances[scope] || len(r.Quotes) != 1 {
					t.Fatalf("%s result = %+v, err = %v", scope, r, err)
				}
				assertValuationReference(t, r.Components["okx:reconciliation"], tc.parts[scope], tc.total, tc.at)
			}
		})
	}
}

func TestAccountValuationReferenceCachesSuccessAndFailureAcrossScopes(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{"success", false},
		{"failure", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				balances := map[string]string{"funding": "30", "trading": "20", "earn": "10"}
				parts := map[string]string{"funding": "1", "trading": "2", "earn": "6"}
				fixtures := okxBalanceFixtures(balances)
				fixtures[assetValuationPath] = reportedPartsAt(observedAt, "9", `{"funding":"1","trading":"2","earn":"6"}`)
				c := fixtureCollector(t, fixtures)
				c.AccountID, c.BatchAt, c.Valuations = "synthetic-account", observedAt, &ValuationCache{}
				baseClient := c.Client
				calls := 0
				c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
					if path == assetValuationPath {
						calls++
						if tc.fail {
							return errors.New("synthetic valuation request failure")
						}
					}
					return baseClient.Get(ctx, credentials, path, query, out)
				})
				for _, scope := range []string{"funding", "trading", "earn"} {
					r, err := c.Collect(t.Context(), scope, nil)
					if err != nil || !r.Complete || len(r.Reasons) != 0 || len(r.Items) != 1 ||
						r.Items[0].Value() == nil || r.Items[0].Value().String() != balances[scope] {
						t.Fatalf("%s result = %+v, err = %v", scope, r, err)
					}
					evidence := r.Components["okx:reconciliation"]
					if tc.fail {
						assertValuationReference(t, evidence, "", "", "")
					} else {
						assertValuationReference(t, evidence, parts[scope], "9", strconv.FormatInt(observedAt.UnixMilli(), 10))
					}
					fixtures[assetValuationPath] = reportedAt(observedAt.Add(time.Second), scope, "999")
				}
				if calls != 1 {
					t.Fatalf("valuation calls = %d, want 1", calls)
				}
			})
		})
	}
}

func TestAccountValuationReferenceTimeoutPreservesBatchEligibility(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := earnFixture(t, observedAt, "1")
		stubFixedEarn(t, &c, map[billPageCursor][]fixedEarnBill{
			{"339", ""}: {testBill(12, "339", "USDT", "-20")}, {"339", "12"}: {},
		})
		baseClient := c.Client
		referenceCalled := false
		c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
			if path == assetValuationPath {
				referenceCalled = true
				<-ctx.Done()
				return ctx.Err()
			}
			return baseClient.Get(ctx, credentials, path, query, out)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		r, err := c.Collect(ctx, "earn", testBook())
		if err != nil || ctx.Err() != nil || !referenceCalled || !r.Complete || len(r.Reasons) != 0 ||
			len(r.Items) != 2 || r.Items[1].Key != "fixed:USDT" || r.Items[1].Value() == nil || r.Items[1].Value().String() != "19.8" {
			t.Fatalf("earn result = %+v, err = %v, batch error = %v, reference called = %v", r, err, ctx.Err(), referenceCalled)
		}
	})
}

func assertValuationReference(t *testing.T, evidence map[string]string, wallet, total, at string) {
	t.Helper()
	if evidence["okxWalletValueUsd"] != wallet || evidence["okxAccountTotalUsd"] != total || evidence["okxValuationAtMillis"] != at {
		t.Fatalf("valuation reference = %v, want wallet %q, total %q, timestamp %q", evidence, wallet, total, at)
	}
	for _, key := range []string{
		"commonQuoteDeltaUsd", "commonQuoteSubtotalUsd", "okxAccountPartsUsd",
		"okxPerCurrencyEqUsd", "okxClassicValueUsd", "okxInvalidValuationPart",
	} {
		if _, ok := evidence[key]; ok {
			t.Errorf("unexpected derived reference field %q in %v", key, evidence)
		}
	}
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
