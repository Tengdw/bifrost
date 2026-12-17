package main

import (
	"context"
	"errors"
	"net/http"

	"bifrost/internal/accounts"
	"bifrost/internal/binance"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/exchange"
	"bifrost/internal/okx"
	"bifrost/internal/okxapi"
	"bifrost/internal/precision"
	"bifrost/internal/trades"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each institution declares the readers that may receive its credentials.
type institution struct {
	account     accounts.Provider
	collect     func(context.Context, string, string, accounts.Credentials, *collection.PriceBook) (collection.Result, error)
	precision   func(context.Context, *http.Client, string) (map[string]precision.Rule, error)
	startReplay func(context.Context, *pgxpool.Pool, *accounts.Service) func(string, string)
}

func binanceInstitution(client *http.Client, synthetic bool, ignored []string, equityQuotes binance.EquityQuoteSource) institution {
	var verifier accounts.Verifier = accounts.NewBinanceVerifier(client)
	if synthetic {
		verifier = exchange.Synthetic{}
	}
	return institution{
		account:   accounts.BinanceProvider(verifier),
		precision: exchange.LoadDisplayPrecision,
		collect: func(ctx context.Context, _ string, scope string, c accounts.Credentials, prices *collection.PriceBook) (collection.Result, error) {
			var reader binance.Requester = &exchange.Reader{Credentials: c, HTTP: client}
			if synthetic {
				reader = exchange.Synthetic{B: c.APIKey == "demo-b"}
			}
			collector := binance.Collector{Client: reader, Prices: prices, IgnoredAssets: ignored, EquityQuotes: equityQuotes, SnapshotAt: current.BatchTime(ctx), QuantityOnly: current.QuantityOnly(ctx)}
			return collector.Collect(ctx, scope)
		},
		startReplay: func(ctx context.Context, pool *pgxpool.Pool, service *accounts.Service) func(string, string) {
			return trades.New(ctx, pool, func(ctx context.Context, id string) (binance.Requester, error) {
				account, err := service.Account(ctx, id)
				if err != nil {
					return nil, err
				}
				if account.Provider != accounts.ProviderBinance {
					return nil, errors.New("account is outside the Binance replay scope")
				}
				c, err := service.Credentials(ctx, id)
				if err != nil {
					return nil, err
				}
				return &exchange.Reader{Credentials: c, HTTP: client}, nil
			}).Trigger
		},
	}
}

func okxInstitution(client *http.Client, synthetic bool) institution {
	signed := okxapi.NewClient("", client)
	var reader okx.Requester = signed
	var verifier accounts.Verifier = accounts.NewOKXVerifier(signed)
	if synthetic {
		reader, verifier = syntheticOKX{}, syntheticOKX{}
	}
	valuations := &okx.ValuationCache{}
	return institution{
		account:   accounts.OKXProvider(verifier),
		precision: okx.LoadDisplayPrecision,
		collect: func(ctx context.Context, id, scope string, c accounts.Credentials, prices *collection.PriceBook) (collection.Result, error) {
			collector := okx.Collector{
				AccountID: id, BatchAt: current.BatchTime(ctx), Client: reader,
				Credentials: c.OKX(), Valuations: valuations, QuantityOnly: current.QuantityOnly(ctx),
			}
			return collector.Collect(ctx, scope, prices)
		},
	}
}

type institutionRegistry map[string]institution

func registerInstitutions(pool *pgxpool.Pool, key []byte, list []institution) (institutionRegistry, *accounts.Service, error) {
	registry := make(institutionRegistry, len(list))
	providers := make([]accounts.Provider, 0, len(list))
	for _, adapter := range list {
		if adapter.collect == nil || adapter.account.Verifier == nil {
			return nil, nil, errors.New("institution verifier and collector are required")
		}
		adapter.account.Features.TradeReplay = adapter.startReplay != nil
		providers = append(providers, adapter.account)
		registry[adapter.account.Provider] = adapter
	}
	service, err := accounts.NewWithProviders(pool, key, providers...)
	return registry, service, err
}

func (registry institutionRegistry) currentService(ctx context.Context, pool *pgxpool.Pool, a *accounts.Service) *current.Service {
	srv := current.NewService(ctx, pool, func(ctx context.Context, id, wallet string, prices *collection.PriceBook) (collection.Result, error) {
		account, err := a.Account(ctx, id)
		if err != nil {
			return collection.Result{}, err
		}
		adapter, ok := registry[account.Provider]
		if !ok {
			return collection.Result{}, errors.New("unknown account provider")
		}
		credentials, err := a.Credentials(ctx, id)
		if err != nil {
			return collection.Result{}, err
		}
		return adapter.collect(ctx, id, wallet, credentials, prices)
	})
	srv.LookupAccount = func(ctx context.Context, id string) (current.AccountMetadata, error) {
		account, err := a.Account(ctx, id)
		if err != nil {
			return current.AccountMetadata{}, err
		}
		return current.AccountMetadata{Provider: account.Provider, Scopes: account.Wallets, PositionScopes: account.PositionScopes}, nil
	}
	srv.Validate = func(ctx context.Context, id string) error { _, err := a.Credentials(ctx, id); return err }
	return srv
}
