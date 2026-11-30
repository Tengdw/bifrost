package okx

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/okxapi"
)

type billPageCursor struct{ billType, after string }

func stubFixedEarn(t *testing.T, c *Collector, pages map[billPageCursor][]fixedEarnBill) {
	t.Helper()
	underlying := c.Client
	c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
		if path != okxapi.AssetBillsHistory {
			return underlying.Get(ctx, credentials, path, query, out)
		}
		key := billPageCursor{query.Get("type"), query.Get("after")}
		want := url.Values{"type": {key.billType}, "pagingType": {"2"}, "limit": {"100"}}
		if key.after != "" {
			want.Set("after", key.after)
		}
		if !slices.Contains([]string{"339", "340", "341", "342"}, key.billType) || query.Encode() != want.Encode() {
			t.Fatalf("unexpected history query %v", query)
		}
		if page, exists := pages[key]; exists {
			delete(pages, key)
			*out.(*[]fixedEarnBill) = page
			return nil
		}
		if key.after == "" {
			return json.Unmarshal([]byte(`[]`), out)
		}
		return errors.New("synthetic history failure")
	})
}

func earnFixture(t *testing.T, valuationAt time.Time, official string) Collector {
	t.Helper()
	return fixtureCollector(t, map[string]string{
		accountConfigPath:  readOnlyConfig,
		earnPath:           `[{"ccy":"USDT","amt":"8","loanAmt":"7","pendingAmt":"1"}]`,
		assetValuationPath: reportedAt(valuationAt, "earn", official),
	})
}

func testBill(id int, billType, asset, change string) fixedEarnBill {
	return fixedEarnBill{BillID: strconv.Itoa(id), Type: billType, Ccy: asset, BalChg: change, Ts: strconv.FormatInt(observedAt.Add(-time.Minute).UnixMilli(), 10)}
}

func TestCollectFixedEarnAcrossBillTypesAndPages(t *testing.T) {
	c := earnFixture(t, observedAt, "192.06")
	first := make([]fixedEarnBill, 100)
	for i := range first {
		first[i] = testBill(200-i, "339", "USDT", "-1")
	}
	first[0].Ccy = "BTC"
	future := testBill(99, "339", "USDT", "-123000")
	future.Ts = strconv.FormatInt(observedAt.Add(time.Millisecond).UnixMilli(), 10)
	pages := map[billPageCursor][]fixedEarnBill{
		{"339", ""}:    first,
		{"339", "101"}: {first[99], testBill(100, "339", "USDT", "-2"), future},
		{"339", "99"}:  {testBill(98, "343", "USDT", "500"), testBill(97, "344", "USDT", "400"), testBill(96, "339", "USD", "-4")},
		{"339", "96"}:  {},
		{"340", ""}:    {first[0], testBill(90, "340", "USDT", "5")},
		{"340", "90"}:  {},
		{"341", ""}:    {testBill(80, "341", "USDT", "3")},
		{"341", "80"}:  {},
		{"342", ""}:    {testBill(75, "342", "USDT", "7"), testBill(73, "342", "USD", "4")},
		{"342", "73"}:  {},
	}
	stubFixedEarn(t, &c, pages)
	r, err := c.Collect(t.Context(), "earn", testBook())
	if err != nil || !r.Complete || !r.ObservedAt.Equal(observedAt) || len(r.Items) != 3 || len(pages) != 0 {
		t.Fatalf("earn collection = %+v, remaining pages = %d, err = %v", r, len(pages), err)
	}
	for i, want := range []struct{ key, asset, quantity, value string }{
		{"USDT", "USDT", "8", "7.92"}, {"fixed:BTC", "BTC", "1", "99"}, {"fixed:USDT", "USDT", "86", "85.14"},
	} {
		item := r.Items[i]
		if item.Key != want.key || item.Wallet != "earn" || item.Asset != want.asset || item.QuantityUnit != want.asset ||
			item.Quantity.String() != want.quantity || item.Value().String() != want.value {
			t.Fatalf("item %d = %+v, want %+v", i, item, want)
		}
	}
	if r.Quotes["USDT"].Source != r.Quotes["fixed:USDT"].Source || r.Components["fixed:USDT"]["principalSource"] != okxapi.AssetBillsHistory {
		t.Fatalf("shared quotes or principal evidence missing: %+v", r)
	}
}

func TestFixedEarnDiscardsUnverifiedHistory(t *testing.T) {
	subscription := testBill(12, "339", "USDT", "-20")
	changed := subscription
	changed.Type = "342"
	for _, tc := range []struct {
		name, reason string
		pages        map[billPageCursor][]fixedEarnBill
	}{
		{"fetch failure", "读取失败", map[billPageCursor][]fixedEarnBill{{"339", ""}: {subscription}}},
		{"null page", "读取失败", map[billPageCursor][]fixedEarnBill{{"339", ""}: nil}},
		{"repeated boundary", "分页停滞", map[billPageCursor][]fixedEarnBill{{"339", ""}: {subscription}, {"339", "12"}: {subscription}}},
		{"newer ID after cursor", "分页无效", map[billPageCursor][]fixedEarnBill{{"339", ""}: {subscription}, {"339", "12"}: {testBill(13, "339", "USDT", "-2")}}},
		{"cross-type collision", "ID 冲突", map[billPageCursor][]fixedEarnBill{{"339", ""}: {subscription}, {"339", "12"}: {}, {"342", ""}: {changed}}},
		{"wrong filter", "类型与查询不符", map[billPageCursor][]fixedEarnBill{{"339", ""}: {changed}}},
		{"invalid amount", "金额或币种无效", map[billPageCursor][]fixedEarnBill{{"339", ""}: {testBill(12, "339", "USDT", "?")}}},
		{"negative principal", "本金为负", map[billPageCursor][]fixedEarnBill{{"340", ""}: {testBill(12, "340", "USDT", "20")}, {"340", "12"}: {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := earnFixture(t, observedAt, "7.92")
			stubFixedEarn(t, &c, tc.pages)
			r, err := c.Collect(t.Context(), "earn", testBook())
			if err != nil || r.Complete || r.QuantityComplete == nil || *r.QuantityComplete || len(r.Items) != 1 || len(r.Reasons) != 1 ||
				!strings.Contains(r.Reasons[0], tc.reason) || r.Items[0].Key != "USDT" ||
				r.Items[0].Value() == nil || r.Items[0].Value().String() != "7.92" {
				t.Fatalf("earn result = %+v, err = %v", r, err)
			}
		})
	}
}

func TestFixedEarnUsesHoldingObservationAndLocalPrice(t *testing.T) {
	for _, tc := range []struct {
		name, official string
		offset         time.Duration
	}{
		{"reference before subscription", "1.00", -2 * time.Second},
		{"reference after refund", "999.00", 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			referenceAt := observedAt.Add(tc.offset)
			c := earnFixture(t, referenceAt, tc.official)
			subscription := testBill(12, "339", "USDT", "-20")
			subscription.Ts = strconv.FormatInt(observedAt.UnixMilli(), 10)
			refund := testBill(13, "340", "USDT", "20")
			refund.Ts = strconv.FormatInt(observedAt.Add(time.Second).UnixMilli(), 10)
			stubFixedEarn(t, &c, map[billPageCursor][]fixedEarnBill{
				{"339", ""}: {subscription}, {"339", "12"}: {},
				{"340", ""}: {refund}, {"340", "13"}: {},
			})
			r, err := c.Collect(t.Context(), "earn", testBook())
			if err != nil || !r.Complete || len(r.Reasons) != 0 || !r.ObservedAt.Equal(observedAt) || len(r.Items) != 2 || len(r.Quotes) != 2 ||
				r.Items[0].Value() == nil || r.Items[0].Value().String() != "7.92" ||
				r.Items[1].Key != "fixed:USDT" || r.Items[1].Quantity.String() != "20" ||
				r.Items[1].Value() == nil || r.Items[1].Value().String() != "19.8" {
				t.Fatalf("earn result = %+v, err = %v", r, err)
			}
			assertValuationReference(t, r.Components["okx:reconciliation"], tc.official, tc.official, strconv.FormatInt(referenceAt.UnixMilli(), 10))
		})
	}
}

func TestFixedEarnMissingLocalQuoteKeepsQuantityAndPricedFlexibleBalance(t *testing.T) {
	c := earnFixture(t, observedAt, "1")
	stubFixedEarn(t, &c, map[billPageCursor][]fixedEarnBill{
		{"339", ""}: {testBill(12, "339", "UNPRICED", "-20")}, {"339", "12"}: {},
	})
	r, err := c.Collect(t.Context(), "earn", testBook())
	if err != nil || r.Complete || r.QuantityComplete == nil || !*r.QuantityComplete || len(r.Items) != 2 || len(r.Quotes) != 1 ||
		r.Items[0].Value() == nil || r.Items[0].Value().String() != "7.92" ||
		r.Items[1].Key != "fixed:UNPRICED" || r.Items[1].Quantity.String() != "20" || r.Items[1].Value() != nil ||
		!slices.Equal(r.Reasons, []string{"UNPRICED 缺少合格 USD 报价"}) {
		t.Fatalf("earn result = %+v, err = %v", r, err)
	}
}

func TestFixedEarnDeadlineKeepsVerifiedFlexibleBalance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := earnFixture(t, observedAt, "7.92")
		underlying := c.Client
		c.Client = fixtureReader(func(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
			if path == okxapi.AssetBillsHistory {
				<-ctx.Done()
				return ctx.Err()
			}
			return underlying.Get(ctx, credentials, path, query, out)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		r, err := c.Collect(ctx, "earn", testBook())
		if err != nil || ctx.Err() != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Value().String() != "7.92" ||
			!slices.Equal(r.Reasons, []string{"OKX 定期简单赚币本金账单未能在采集窗口内读完（339）"}) {
			t.Fatalf("earn result = %+v, err = %v, batch err = %v", r, err, ctx.Err())
		}
	})
}
