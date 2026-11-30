package binance

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	spotAccountPath  = "/api/v3/account"
	walletDetailPath = "/sapi/v1/asset/wallet/balance"
	flexPositionPath = "/sapi/v1/simple-earn/flexible/position"

	spotUSD     = `{"asset":"USD","free":"3","locked":"2"}`
	spotUSDT    = `{"asset":"USDT","free":"12","locked":"0"}`
	spotLDUSDT  = `{"asset":"LDUSDT","free":"9","locked":"0.17"}`
	earnUSDT    = `{"asset":"USDT","free":"9.420001","locked":"0"}`
	flexUSDT    = `{"asset":"USDT","productId":"USDT001","totalAmount":"9.42"}`
	spotWallet  = `{"walletName":"Spot","balance":"0.0002","assetBalances":[` + spotUSD + `,` + spotUSDT + `]}`
	earnWallet  = `{"walletName":"Earn","balance":"0.0004","assetBalances":[` + earnUSDT + `]}`
	spotAccount = `{"balances":[` + spotUSD + `,` + spotUSDT + `,` + spotLDUSDT + `]}`
)

type spotEarnFixture struct {
	t     *testing.T
	data  fixture
	calls []string
}

func (f *spotEarnFixture) Do(ctx context.Context, method, path string, q url.Values, out any) error {
	f.t.Helper()
	f.calls = append(f.calls, path+q.Get("current"))
	if method != "GET" || (path == walletDetailPath && q.Get("needBalanceDetail") != "true") ||
		(path == flexPositionPath && (q.Get("current") == "" || q.Get("size") != "100")) {
		f.t.Fatalf("unexpected request: %s %s %v", method, path, q)
	}
	return f.data.Do(ctx, method, path, q, out)
}

func TestSpotExcludesOnlyCorroboratedEarnShadows(t *testing.T) {
	ldr := `{"asset":"LDR","free":"4","locked":"0"}`
	ldWalletOnly := `{"asset":"LDEARNONLY","free":"6","locked":"0"}`
	ldProductOnly := `{"asset":"LDPRODUCTONLY","free":"7","locked":"0"}`
	f := &spotEarnFixture{t: t, data: fixture{
		spotAccountPath: `{"balances":[` + strings.Join([]string{spotUSD, spotUSDT, spotLDUSDT, ldr, ldWalletOnly, ldProductOnly}, ",") + `]}`,
		walletDetailPath: `[` + strings.Replace(spotWallet, spotUSDT, spotUSDT+`,`+ldr, 1) + `,` +
			strings.Replace(earnWallet, earnUSDT, earnUSDT+`,{"asset":"R","free":"4","locked":"0"},{"asset":"EARNONLY","free":"6","locked":"0"}`, 1) + `]`,
		flexPositionPath + "1": `{"rows":[{"asset":"R","productId":"R001","totalAmount":"4"},{"asset":"PRODUCTONLY","productId":"P001","totalAmount":"7"}],"total":3}`,
		flexPositionPath + "2": `{"rows":[` + flexUSDT + `],"total":3}`,
	}}
	at := time.Unix(1000, 0)
	fx := Quote{Price: d("0.99"), Source: "synthetic", PricedAt: at}
	c := Collector{Client: f, Prices: FreezePrices(nil, nil, &fx), Now: func() time.Time { return at }}
	r, err := c.Collect(context.Background(), "spot")
	if err != nil || r.Complete || len(r.Items) != 5 {
		t.Fatalf("spot = %+v, err = %v", r, err)
	}
	if got := r.Components["LDUSDT"]; got["earnShadowAsset"] != "USDT" || got["free"] != "9" || got["locked"] != "0.17" {
		t.Fatalf("shadow components = %v", got)
	}
	quantities := map[string]string{"USD": "5", "USDT": "12", "LDR": "4", "LDEARNONLY": "6", "LDPRODUCTONLY": "7"}
	for _, item := range r.Items {
		if want := quantities[item.Asset]; item.Quantity.String() != want {
			t.Errorf("%s quantity = %s, want %s", item.Asset, item.Quantity, want)
		}
		if strings.HasPrefix(item.Asset, "LD") && (item.Price != nil || item.Value() != nil) {
			t.Errorf("%s unexpectedly valued: %+v", item.Asset, item)
		}
		delete(quantities, item.Asset)
	}
	if len(quantities) != 0 {
		t.Fatalf("missing holdings: %v", quantities)
	}
	if got, want := strings.Join(f.calls, ","), strings.Join([]string{spotAccountPath, walletDetailPath, flexPositionPath + "1", flexPositionPath + "2"}, ","); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
}

func TestSpotPreservesPricedLDAssetWithMatchingEarnUnderlying(t *testing.T) {
	at := time.Unix(1000, 0)
	fx := Quote{Price: d("0.99"), Source: "synthetic", PricedAt: at}
	ldo := `{"asset":"LDO","free":"4","locked":"1"}`
	f := &spotEarnFixture{t: t, data: fixture{
		spotAccountPath:        `{"balances":[` + spotUSD + `,` + ldo + `]}`,
		walletDetailPath:       `[{"walletName":"Spot","assetBalances":[` + spotUSD + `]},{"walletName":"Earn","assetBalances":[{"asset":"O","free":"9","locked":"0"}]}]`,
		flexPositionPath + "1": `{"rows":[{"asset":"O","productId":"O001","totalAmount":"9"}],"total":1}`,
	}}
	c := Collector{Client: f, Prices: FreezePrices(nil, map[string]Quote{"LDO": {Price: d("2"), Source: "synthetic", PricedAt: at}}, &fx), Now: func() time.Time { return at }}
	r, err := c.Collect(context.Background(), "spot")
	if err != nil || !r.Complete || len(r.Items) != 2 {
		t.Fatalf("spot = %+v, err = %v", r, err)
	}
	item := r.Items[1]
	if value := item.Value(); item.Asset != "LDO" || item.Quantity.String() != "5" || value == nil || value.String() != "9.9" {
		t.Fatalf("LDO holding = %+v, value = %v", item, item.Value())
	}
	if len(f.calls) != 1 || f.calls[0] != spotAccountPath {
		t.Fatalf("calls = %v", f.calls)
	}
}

func TestSpotPreservesShadowCandidatesWithIncompleteEvidence(t *testing.T) {
	validWallets := `[` + spotWallet + `,` + earnWallet + `]`
	validFlexible := `{"rows":[` + flexUSDT + `],"total":1}`
	for _, tt := range []struct {
		name, wallets, flexible string
		calledFlexible          bool
	}{
		{name: "wallet request fails", flexible: validFlexible},
		{name: "wallet summary only", wallets: `[{"walletName":"Spot","balance":"0"},` + earnWallet + `]`, flexible: validFlexible},
		{name: "empty spot detail", wallets: `[{"walletName":"Spot","assetBalances":[]},` + earnWallet + `]`, flexible: validFlexible},
		{name: "truncated spot detail", wallets: strings.Replace(validWallets, `,`+spotUSDT, "", 1), flexible: validFlexible},
		{name: "extra wallet asset", wallets: strings.Replace(validWallets, spotUSDT, spotUSDT+`,{"asset":"X","free":"1","locked":"0"}`, 1), flexible: validFlexible},
		{name: "spot quantity differs", wallets: strings.Replace(validWallets, `"free":"3"`, `"free":"4"`, 1), flexible: validFlexible},
		{name: "missing earn wallet", wallets: `[` + spotWallet + `]`, flexible: validFlexible},
		{name: "empty earn detail", wallets: `[` + spotWallet + `,{"walletName":"Earn","assetBalances":[]}]`, flexible: validFlexible},
		{name: "invalid earn detail quantity", wallets: strings.Replace(validWallets, `"9.420001"`, `""`, 1), flexible: validFlexible},
		{name: "flexible request fails", wallets: validWallets, calledFlexible: true},
		{name: "flexible rows missing", wallets: validWallets, flexible: `{"total":1}`, calledFlexible: true},
		{name: "flexible total missing", wallets: validWallets, flexible: `{"rows":[` + flexUSDT + `]}`, calledFlexible: true},
		{name: "truncated flexible rows", wallets: validWallets, flexible: `{"rows":[` + flexUSDT + `],"total":2}`, calledFlexible: true},
		{name: "no flexible holding", wallets: validWallets, flexible: `{"rows":[],"total":0}`, calledFlexible: true},
		{name: "flexible redemption in progress", wallets: validWallets, flexible: strings.Replace(validFlexible, `"totalAmount"`, `"redeemingAmt":"1","totalAmount"`, 1), calledFlexible: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &spotEarnFixture{t: t, data: fixture{spotAccountPath: spotAccount, walletDetailPath: tt.wallets, flexPositionPath + "1": tt.flexible}}
			r, err := (Collector{Client: f}).Collect(context.Background(), "spot")
			if err != nil || r.Complete || len(r.Items) != 3 {
				t.Fatalf("spot = %+v, err = %v", r, err)
			}
			item := r.Items[2]
			if item.Asset != "LDUSDT" || item.Quantity.String() != "9.17" || item.Price != nil || r.Components[item.Key]["earnShadowAsset"] != "" {
				t.Fatalf("unconfirmed item = %+v, components = %v", item, r.Components[item.Key])
			}
			if called := len(f.calls) > 2; called != tt.calledFlexible {
				t.Fatalf("calls = %v", f.calls)
			}
		})
	}
}

func TestSpotSkipsEarnEvidenceForZeroLDQuantity(t *testing.T) {
	f := &spotEarnFixture{t: t, data: fixture{
		spotAccountPath: `{"balances":[` + spotUSD + `,{"asset":"LDUSDT","free":"0","locked":"0"}]}`,
	}}
	r, err := (Collector{Client: f}).Collect(context.Background(), "spot")
	if err != nil || !r.Complete || len(r.Items) != 1 || len(f.calls) != 1 {
		t.Fatalf("spot = %+v, err = %v, calls = %v", r, err, f.calls)
	}
}

func TestSpotReconcilesEarnUsingOnlyIgnoredOrdinaryBalance(t *testing.T) {
	const ignored = `{"asset":"IGNORED","free":"2","locked":"1"}`
	for _, tc := range []struct {
		name          string
		walletBalance string
		match         bool
	}{
		{"matching", ignored, true},
		{"mismatched", `{"asset":"IGNORED","free":"2","locked":"0"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Collector{IgnoredAssets: []string{"IGNORED"}, Client: fixture{
				spotAccountPath:        `{"balances":[` + ignored + `,` + spotLDUSDT + `]}`,
				walletDetailPath:       `[{"walletName":"Spot","assetBalances":[` + tc.walletBalance + `]},` + earnWallet + `]`,
				flexPositionPath + "1": `{"rows":[` + flexUSDT + `],"total":1}`,
			}}
			r, err := c.Collect(context.Background(), "spot")
			if err != nil || r.Complete != tc.match || r.Components["IGNORED"] != nil {
				t.Fatalf("spot = %+v, err = %v", r, err)
			}
			shadow := r.Components["LDUSDT"]["earnShadowAsset"]
			if tc.match {
				if shadow != "USDT" || len(r.Items) != 0 || len(r.Reasons) != 0 {
					t.Fatalf("confirmed shadow = %+v", r)
				}
			} else if shadow != "" || len(r.Items) != 1 || r.Items[0].Asset != "LDUSDT" || r.Items[0].Price != nil {
				t.Fatalf("unconfirmed shadow = %+v", r)
			}
		})
	}
}
