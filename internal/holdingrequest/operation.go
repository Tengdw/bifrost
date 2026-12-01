package holdingrequest

import "context"

type Stage string

const (
	BinanceClock       Stage = "binance_clock"
	SpotBalance        Stage = "spot_balance"
	SpotEarnReconcile  Stage = "spot_earn_reconciliation"
	FundingBalance     Stage = "funding_balance"
	FundingWallet      Stage = "funding_wallet_detail"
	BStocksDirectory   Stage = "bstocks_directory"
	EquityDirectory    Stage = "equity_directory"
	EquityQuote        Stage = "equity_quote"
	EarnFlexible       Stage = "earn_flexible"
	EarnLocked         Stage = "earn_locked"
	EarnFixedBills     Stage = "earn_fixed_bills"
	FuturesConfig      Stage = "futures_config"
	FuturesBalance     Stage = "futures_balance"
	FuturesPositions   Stage = "futures_positions"
	OKXAccountConfig   Stage = "okx_account_config"
	TradingBalance     Stage = "trading_balance"
	TradingPositions   Stage = "trading_positions"
	ValuationReference Stage = "valuation_reference"
)

type operation struct {
	stage Stage
	page  int
}

type operationKey struct{}

func WithOperation(ctx context.Context, stage Stage, page int) context.Context {
	return context.WithValue(ctx, operationKey{}, operation{stage, page})
}

func WithDefaultOperation(ctx context.Context, stage Stage, page int) context.Context {
	if ctx.Value(operationKey{}) != nil {
		return ctx
	}
	return WithOperation(ctx, stage, page)
}

func operationFromContext(ctx context.Context) operation {
	op, _ := ctx.Value(operationKey{}).(operation)
	return op
}
