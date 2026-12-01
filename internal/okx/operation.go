package okx

import (
	"context"
	"net/url"

	"bifrost/internal/holdingrequest"
	"bifrost/internal/okxapi"
)

type holdingsRequester struct{ Requester }

func (r holdingsRequester) Get(ctx context.Context, credentials okxapi.Credentials, path string, query url.Values, out any) error {
	var stage holdingrequest.Stage
	switch path {
	case okxapi.AccountConfig:
		stage = holdingrequest.OKXAccountConfig
	case fundingPath:
		stage = holdingrequest.FundingBalance
	case tradingPath:
		stage = holdingrequest.TradingBalance
	case "/api/v5/account/positions":
		stage = holdingrequest.TradingPositions
	case earnPath:
		stage = holdingrequest.EarnFlexible
	case okxapi.AssetBillsHistory:
		stage = holdingrequest.EarnFixedBills
	case assetValuationPath:
		stage = holdingrequest.ValuationReference
	}
	return r.Requester.Get(holdingrequest.WithDefaultOperation(ctx, stage, 0), credentials, path, query, out)
}
