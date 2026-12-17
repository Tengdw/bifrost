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
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/binance"
	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/exchange"
	"bifrost/internal/historymigration"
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
	independentReads := false
	var checkHistory func(context.Context) error
	if mode == "readonly" {
		switch os.Getenv("BIFROST_SNAPSHOT_READ_MODE") {
		case "", "independent":
			independentReads = true
			checkHistory = func(ctx context.Context) error { return verifySnapshotHistory(ctx, pool) }
		case "legacy":
		default:
			return nil, errors.New("BIFROST_SNAPSHOT_READ_MODE must be independent or legacy")
		}
	}
	mux := http.NewServeMux()
	if mode == "readonly" && !independentReads {
		mux.Handle("GET /api/v1/valuation", http.NotFoundHandler())
	}
	displayRules := precision.Store{Pool: pool}
	mux.Handle("GET /api/v1/display-precision", httpapi.DisplayPrecision(displayRules.Config))
	mux.HandleFunc("GET /api/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": mode, "independentSnapshots": independentReads})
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
			effectiveAt, err := equityExtendedTradesEffectiveAt()
			if err != nil {
				return nil, err
			}
			credentials, err := longbridgeCredentials()
			if err != nil {
				return nil, err
			}
			if credentials.AppKey != "" {
				quotes := longbridge.NewClient(credentials.AppKey, credentials.AppSecret, credentials.AccessToken)
				context.AfterFunc(ctx, quotes.Close)
				equityQuotes = longbridge.NewProviderWithExtendedTrades(quotes, effectiveAt)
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
		if equityQuotes != nil && mode == "readonly" {
			srv.EnableIndependentSnapshots(equityQuotes)
		} else {
			srv.EnableIndependentSnapshots(nil)
		}
		srv.IndependentSnapshots = independentReads
		// 旧读模式先取行情，合成工作区也按实际取价时间与余额观察时间核对。
		srv.PrefetchLegacyPrices = !independentReads
		srv.SetExecutor(holdingrequest.NewExecutor(timeouts, requestGate, 4, int(pool.Config().MaxConns)))
		configurePublicPrices(srv, client, mode == "synthetic")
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
			if err := srv.StartSchedulerWithCheck(ctx, automatic, checkHistory); err != nil {
				return nil, err
			}
			if !independentReads {
				slog.InfoContext(ctx, "workspace snapshot reads use legacy mode")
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

func configurePublicPrices(srv *current.Service, client *http.Client, synthetic bool) {
	srv.LoadPrices = func(ctx context.Context, _ bool) (*collection.PriceBook, error) {
		if synthetic {
			return exchange.Synthetic{}.Prices(time.Now()), nil
		}
		return exchange.LoadPrices(ctx, client)
	}
	if !synthetic {
		srv.LoadOKXPrices = func(ctx context.Context) (map[string]collection.Quote, error) {
			return okx.LoadUSDTQuotes(ctx, client)
		}
	}
}

func verifySnapshotHistory(ctx context.Context, pool *pgxpool.Pool) error {
	summary, err := historymigration.New(pool).VerifyAll(ctx)
	if err != nil {
		return fmt.Errorf("cannot verify snapshot history (%s); inspect with bifrost-history verify", applog.FailureReason(err))
	}
	if summary.Pending != 0 || summary.Differences != 0 {
		return fmt.Errorf("independent snapshot reads blocked: pending=%d differences=%d; inspect with bifrost-history verify",
			summary.Pending, summary.Differences)
	}
	slog.InfoContext(ctx, "snapshot history verified",
		"legacy_batches", summary.Batches, "confirmations", summary.Confirmations, "quoted_items", summary.QuotedItems,
		"unknown_quotes", summary.UnknownQuotes, "unobserved_scopes", summary.UnobservedScopes, "manual_estimates", summary.ManualEstimates)
	return nil
}
