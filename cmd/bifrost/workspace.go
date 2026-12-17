package main

import (
	"bifrost/internal/okx"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"bifrost/internal/binance"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/httpapi"
	"bifrost/internal/longbridge"
	"bifrost/internal/postgres"
	"bifrost/internal/precision"
	"bifrost/internal/trades"
	"github.com/jackc/pgx/v5/pgxpool"
)

func readSecret(path string) (string, error) {
	if path == "" {
		return "", errors.New("secret file path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read configured secret file")
	}
	return strings.TrimSpace(string(data)), nil
}

func workspace(ctx context.Context, pool *pgxpool.Pool, mode string) (http.Handler, error) {
	mux := http.NewServeMux()
	displayRules := precision.Store{Pool: pool}
	mux.Handle("GET /api/v1/display-precision", httpapi.DisplayPrecision(displayRules.Config))
	mux.HandleFunc("GET /api/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": mode, "independentSnapshots": false})
	})
	if mode == "snapshot" {
		mux.Handle("/api/", httpapi.New(postgres.Store{Pool: pool}))
	} else {
		timeouts, err := syncTimeouts(os.Getenv)
		if err != nil {
			return nil, err
		}
		encoded, err := readSecret(os.Getenv("MASTER_KEY_FILE"))
		if err != nil {
			return nil, err
		}
		key, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(key) != 32 {
			return nil, errors.New("MASTER_KEY_FILE must contain 32 bytes in base64")
		}
		client := exchange.Client()
		// 合成与实盘绑定不能共享同一数据库，避免测试凭据被送到外网。
		var stored string
		if err = pool.QueryRow(ctx, "select mode from bifrost.workspace_config where singleton").Scan(&stored); err != nil || stored != mode {
			return nil, errors.New("workspace mode mismatch; explicitly migrate a dedicated database with matching -mode")
		}
		var ignoredAssets []string
		if err := pool.QueryRow(ctx, "SELECT ignored_assets FROM bifrost.precision_configs WHERE exchange='binance'").Scan(&ignoredAssets); err != nil {
			return nil, fmt.Errorf("load ignored Binance assets: %w", err)
		}
		var requestGate *holdingrequest.Gate
		if mode == "readonly" {
			requestGate = holdingrequest.NewGate(holdingrequest.PostgresBans{Pool: pool})
			client.Transport = requestGate.Protect(client.Transport)
		}
		var equityQuotes *longbridge.Provider
		if mode == "readonly" {
			credentials, err := longbridgeCredentials()
			if err != nil {
				return nil, err
			}
			if credentials.AppKey != "" {
				quotes := longbridge.NewClient(credentials.AppKey, credentials.AppSecret, credentials.AccessToken)
				context.AfterFunc(ctx, quotes.Close)
				equityQuotes = longbridge.NewProvider(quotes)
			}
		}
		var liveEquities binance.EquityQuoteSource
		if equityQuotes != nil {
			liveEquities = equityQuotes
		}
		institutions := []institution{
			binanceInstitution(client, mode == "synthetic", ignoredAssets, liveEquities),
			okxInstitution(client, mode == "synthetic"),
		}
		registry, a, err := registerInstitutions(pool, key, institutions)
		if err != nil {
			return nil, err
		}
		srv := registry.currentService(ctx, pool, a)
		srv.SetRequestGate(requestGate)
		srv.EnableIndependentSnapshots(liveEquities)
		srv.SetExecutor(holdingrequest.NewExecutor(timeouts, requestGate, 4, int(pool.Config().MaxConns)))
		srv.LoadPrices = func(ctx context.Context, includesOKX bool) *collection.PriceBook {
			if mode == "synthetic" {
				return exchange.Synthetic{}.Prices(current.BatchTime(ctx))
			}
			if !includesOKX {
				return exchange.LoadPrices(ctx, client)
			}
			fallback := make(chan map[string]collection.Quote, 1)
			go func() {
				var quotes map[string]collection.Quote
				err := holdingrequest.Run(holdingrequest.ForkRequests(ctx), func(ctx context.Context) (err error) {
					quotes, err = okx.LoadUSDTQuotes(ctx, client)
					return err
				})
				if err != nil {
					quotes = nil
					slog.WarnContext(ctx, "OKX spot fallback unavailable", "reason", holdingrequest.Classified(err).Code)
				}
				fallback <- quotes
			}()
			book := exchange.LoadPrices(ctx, client)
			return book.WithOKXUSDT(<-fallback)
		}
		srv.AllAccounts = func(ctx context.Context) ([]string, error) {
			list, err := a.List(ctx)
			if err != nil {
				return nil, err
			}
			ids := []string{}
			for _, account := range list {
				if account.DisabledAt == nil {
					ids = append(ids, account.ID)
				}
			}
			return ids, nil
		}
		if mode == "readonly" {
			var historicalEquities exchange.HistoricalEquitySource
			if equityQuotes != nil {
				historicalEquities = equityQuotes
			}
			srv.EnableClosingPriceBackfill(exchange.NewHistoricalPrices(client, historicalEquities))
			replayReaders := make(map[string]func(string, string))
			for provider, adapter := range registry {
				if adapter.startReplay != nil {
					replayReaders[provider] = adapter.startReplay(ctx, pool, a)
				}
			}
			tradeService := trades.New(ctx, pool, nil)
			tradeService.SupportsReplay = func(provider string) bool { return replayReaders[provider] != nil }
			srv.OnWalletRecorded = func(id, scope string) {
				account, err := a.Account(ctx, id)
				if err != nil {
					return
				}
				if trigger := replayReaders[account.Provider]; trigger != nil {
					trigger(id, scope)
				}
			}
			mux.Handle("GET /api/v1/replay", tradeService.Handler())
			automatic := os.Getenv("BIFROST_DISABLE_AUTO_SYNC") != "1"
			if automatic {
				a.OnBound = srv.CollectBound
			}
			if err := srv.StartScheduler(ctx, automatic); err != nil {
				return nil, err
			}
			if automatic {
				for provider, adapter := range registry {
					if load := adapter.precision; load != nil {
						go displayRules.Run(ctx, provider, func(ctx context.Context, market string) (map[string]precision.Rule, error) {
							return load(ctx, client, market)
						})
					}
				}
			}
		} else if err := srv.Recover(ctx); err != nil {
			return nil, err
		}
		ah := a.Handler()
		mux.Handle("/api/v1/accounts", ah)
		mux.Handle("/api/v1/accounts/", ah)
		mux.Handle("/api/", srv.Handler())
	}
	return mux, nil
}
