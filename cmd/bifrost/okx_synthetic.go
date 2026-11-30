package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"bifrost/internal/accounts"
	"bifrost/internal/okxapi"
)

// Synthetic mode only accepts these fictional credentials and never uses HTTP.
type syntheticOKX struct{}

func (syntheticOKX) Verify(_ context.Context, c accounts.Credentials) (string, error) {
	if c.APIKey != "demo-okx" || c.APISecret != "fixture-only" || c.Passphrase != "fixture-passphrase" {
		return "", accounts.ErrInvalid
	}
	return "10001", nil
}

func (syntheticOKX) Get(_ context.Context, _ okxapi.Credentials, path string, _ url.Values, out any) error {
	var data string
	now := time.Now().UnixMilli()
	switch path {
	case okxapi.AccountConfig:
		data = `[{"uid":"10001","acctLv":"2","posMode":"net_mode","perm":"read_only"}]`
	case "/api/v5/asset/balances":
		data = `[{"ccy":"USDT","bal":"100","availBal":"80","frozenBal":"20"}]`
	case "/api/v5/account/balance":
		data = fmt.Sprintf(`[{"uTime":"%d","totalEq":"250","details":[{"ccy":"USD","eq":"250","eqUsd":"250","cashBal":"250"}]}]`, now)
	case "/api/v5/account/positions":
		data = "[]"
	case "/api/v5/finance/savings/balance":
		data = `[{"ccy":"USDT","amt":"50","loanAmt":"40","pendingAmt":"10","earnings":"1"}]`
	case okxapi.AssetBillsHistory:
		data = "[]"
	case "/api/v5/asset/asset-valuation":
		data = fmt.Sprintf(`[{"ts":"%d","totalBal":"399.70","details":{"trading":"250","funding":"99.80","earn":"49.90","classic":"0"}}]`, now)
	default:
		return errors.New("unsupported synthetic OKX request")
	}
	return json.Unmarshal([]byte(data), out)
}
