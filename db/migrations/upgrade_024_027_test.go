package migrations

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bifrost/internal/accounts"
	"bifrost/internal/current"
	"bifrost/internal/httpapi"
	"bifrost/internal/precision"
	"bifrost/internal/priceobservations"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	legacyAccountID  = "003c0ab2-de2a-4f0f-b750-1bb29158bd9d"
	legacyCloseBatch = "75ed2f54-5784-4034-b725-b0e9b1798f6e"
	legacyPublic     = "example"
	legacyPrivate    = "fixture only"
)

// Run with local PostgreSQL server binaries and a non-root user:
// BIFROST_UPGRADE_PGBIN="$(pg_config --bindir)" go test -count=1 -v ./db/migrations -run '^TestPopulatedUpgradeFrom024$'
func TestPopulatedUpgradeFrom024(t *testing.T) {
	pool := upgradeTestPostgres(t)
	ctx := t.Context()
	boundary := time.Date(2025, 1, 1, 16, 0, 0, 0, time.UTC)
	observedAt := boundary.Add(30 * time.Second)
	key := make([]byte, 32)
	seedUpgrade024(t, pool, key, boundary, observedAt)

	for _, stage := range []string{"upgrade", "repeat"} {
		if err := Apply(ctx, pool); err != nil {
			t.Fatalf("%s with production migration runner: %v", stage, err)
		}
	}
	var applied int
	err := pool.QueryRow(ctx, "SELECT count(*) FROM bifrost.schema_migrations WHERE name = ANY($1)", []string{
		"025_account_providers.sql", "026_current_scopes.sql", "027_okx_display_precision.sql", "028_retry_okx_option_precision.sql",
		"041_equity_close_validity.sql", "042_quantity_failure_codes.sql",
	}).Scan(&applied)
	if err != nil || applied != 6 {
		t.Fatalf("migration records for 025–028 and 041–042: got %d, want 6 (error: %v)", applied, err)
	}

	accountService, err := accounts.New(pool, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := accountService.Credentials(ctx, legacyAccountID)
	if err != nil {
		t.Fatalf("read legacy credentials with current accounts service: %v", err)
	}
	if credentials.APIKey != legacyPublic || credentials.APISecret != legacyPrivate {
		t.Fatal("legacy credential values did not survive migration")
	}

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/accounts", accountService.Handler())
	mux.Handle("GET /api/v1/display-precision", httpapi.DisplayPrecision(precision.Store{Pool: pool}.Config))
	mux.Handle("/api/", current.NewService(ctx, pool, nil).Handler())

	var bound []accounts.Account
	getUpgradeJSON(t, mux, "/api/v1/accounts", &bound)
	if len(bound) != 1 || bound[0].ID != legacyAccountID || bound[0].Provider != "binance" || bound[0].Alias != "024 fixture" {
		t.Fatalf("legacy account identity changed: %+v", bound)
	}

	type dayClose struct {
		Date       string     `json:"date"`
		ObservedAt *time.Time `json:"observedAt"`
		ClosingUSD *string    `json:"closingUsd"`
	}
	selection := "?basis=day_close&accountIds=" + legacyAccountID
	var prior dayClose
	getUpgradeJSON(t, mux, "/api/v1/calendar/2025-01-01"+selection, &prior)
	if prior.Date != "2025-01-01" || prior.ObservedAt != nil || prior.ClosingUSD != nil {
		t.Fatalf("previous day picked a snapshot observed after midnight: %+v", prior)
	}
	var close dayClose
	getUpgradeJSON(t, mux, "/api/v1/calendar/2025-01-02"+selection, &close)
	if close.Date != "2025-01-02" || close.ObservedAt == nil || !close.ObservedAt.Equal(observedAt) || close.ClosingUSD == nil || *close.ClosingUSD != "98.75" {
		t.Fatalf("legacy day close: got %+v, want date 2025-01-02, observation %s, and USD 98.75", close, observedAt)
	}

	var positions struct {
		Items []map[string]string `json:"items"`
	}
	getUpgradeJSON(t, mux, "/api/v1/positions?batchId="+legacyCloseBatch+"&accountIds="+legacyAccountID+"&wallet=usdm", &positions)
	quantities := make(map[string]string)
	for _, row := range positions.Items {
		if row["accountId"] != legacyAccountID || row["provider"] != "binance" || row["wallet"] != "usdm" || row["symbol"] != "BTCUSDT" || row["marginAsset"] != "USDT" || row["positionId"] != "" || row["marginMode"] != "" {
			t.Errorf("legacy position identity changed: %v", row)
		}
		quantities[row["side"]] = row["quantity"]
	}
	if len(positions.Items) != 2 || !maps.Equal(quantities, map[string]string{"LONG": "0.125", "SHORT": "-0.25"}) {
		t.Fatalf("legacy position sides and quantities changed: %v", positions.Items)
	}

	var config precision.Config
	getUpgradeJSON(t, mux, "/api/v1/display-precision?exchange=okx", &config)
	if config.CashDigits["USDT"] != 2 || len(config.Markets) != 5 {
		t.Fatalf("migration 027 did not seed OKX cash precision and market catalogs: %+v", config)
	}

	if _, err := pool.Exec(ctx, `
		DELETE FROM bifrost.schema_migrations WHERE name='028_retry_okx_option_precision.sql';
		UPDATE bifrost.precision_markets SET retry_at=now()+interval '1 day'
		WHERE exchange='okx' AND market IN ('option','spot');
	`); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, pool); err != nil {
		t.Fatalf("upgrade after failed initial option refresh: %v", err)
	}
	var optionReady, spotDeferred bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT retry_at IS NULL FROM bifrost.precision_markets WHERE exchange='okx' AND market='option'),
		(SELECT retry_at IS NOT NULL FROM bifrost.precision_markets WHERE exchange='okx' AND market='spot')
	`).Scan(&optionReady, &spotDeferred); err != nil || !optionReady || !spotDeferred {
		t.Fatalf("retry reset: option ready %t, spot deferred %t, error %v", optionReady, spotDeferred, err)
	}
}

func TestEquityCutoffMigrationPreservesExistingObservation(t *testing.T) {
	pool := upgradeTestPostgres(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA bifrost"); err != nil {
		t.Fatal(err)
	}
	apply := func(name string) {
		t.Helper()
		sql, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	for _, name := range []string{
		"033_price_observations.sql", "036_closing_price_backfill.sql", "041_equity_close_validity.sql",
		"045_equity_quote_source_session.sql", "046_equity_fallback_evidence.sql",
	} {
		apply(name)
	}
	target := time.Date(2026, 7, 8, 19, 45, 0, 0, time.UTC)
	received := target.Add(time.Minute)
	key := priceobservations.Key{Instrument: "synthetic:MU", Scope: priceobservations.Shared}
	if _, err := pool.Exec(ctx, `INSERT INTO bifrost.price_observations
		(instrument,scope,target_at,attempted_at,origin,source,path,market,quote_currency,reference_price,
		market_at,received_at,inverse,trading_day,market_open,verified_close,valid_before,source_session)
		VALUES ($1,$2,$3,$4,'live','synthetic minute','MU/USD','us_equity','USD',103.125,$3,$4,false,'2026-07-08',true,false,$5,'regular')`,
		key.Instrument, key.Scope, target, received, target.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	apply("047_equity_price_selection_cutoff.sql")
	obs, err := priceobservations.NewStore(pool).QuoteAtTarget(ctx, key, target)
	if err != nil || obs == nil {
		t.Fatalf("read migrated observation: %+v, %v", obs, err)
	}
	q := obs.Quote
	if !q.SelectedAt.IsZero() || q.Price.String() != "103.125" || q.SourceSession != "regular" ||
		!q.PricedAt.Equal(target) || !q.ReceivedAt.Equal(received) {
		t.Fatalf("migration changed recorded quote or inferred a cutoff: %+v", q)
	}
}

func upgradeTestPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	bin := os.Getenv("BIFROST_UPGRADE_PGBIN")
	if bin == "" {
		t.Skip("set BIFROST_UPGRADE_PGBIN to a local PostgreSQL server bin directory")
	}
	// Keep the private socket path short enough for systems with a 104-byte limit.
	dir, err := os.MkdirTemp("/tmp", "bifrost-upgrade-")
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	logPath := filepath.Join(dir, "postgres.log")
	pgctl := filepath.Join(bin, "pg_ctl")
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(data, "postmaster.pid")); !errors.Is(err, os.ErrNotExist) {
			out, err := exec.Command(pgctl, "-D", data, "-m", "fast", "-w", "-t", "15", "stop").CombinedOutput()
			if err != nil {
				t.Errorf("stop temporary PostgreSQL at %s: %v\n%s", dir, err, out)
				return
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove temporary PostgreSQL directory: %v", err)
		}
	})
	if out, err := exec.CommandContext(t.Context(), filepath.Join(bin, "initdb"), "-D", data, "-A", "trust", "-U", "bifrost_upgrade", "--locale=C", "-E", "UTF8").CombinedOutput(); err != nil {
		t.Fatalf("initialize temporary PostgreSQL: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), pgctl, "-D", data, "-l", logPath, "-o", "-h '' -k "+dir+" -p 5432", "-w", "-t", "15", "start").CombinedOutput(); err != nil {
		log, _ := os.ReadFile(logPath)
		t.Fatalf("start temporary PostgreSQL: %v\n%s\n%s", err, out, log)
	}
	t.Setenv("PGSERVICE", "")
	dsn := "host=" + dir + " port=5432 user=bifrost_upgrade dbname=postgres sslmode=disable connect_timeout=5 target_session_attrs=any"
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedUpgrade024(t *testing.T, pool *pgxpool.Pool, key []byte, boundary, observedAt time.Time) {
	t.Helper()
	// The 024 credential envelope used only these JSON fields and the UUID as AES-GCM associated data.
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	plaintext := []byte(`{"apiKey":"` + legacyPublic + `","apiSecret":"` + legacyPrivate + `"}`)
	ciphertext := aead.Seal(nil, nonce, plaintext, []byte(legacyAccountID))

	entries, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		ctx := t.Context()
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".sql") || name > "024_ignore_sns.sql" {
				continue
			}
			sql, err := files.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("apply legacy migration %s: %w", name, err)
			}
			if name == "001_snapshot.sql" {
				if _, err := tx.Exec(ctx, "CREATE TABLE bifrost.schema_migrations(name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, "INSERT INTO bifrost.schema_migrations(name) VALUES($1)", name); err != nil {
				return err
			}
		}
		var fixture pgx.Batch
		fixture.Queue(`INSERT INTO bifrost.accounts(id, exchange, exchange_uid, alias, enabled_from)
			VALUES ($1, 'binance', '42424', '024 fixture', $2::timestamptz - interval '1 day')`, legacyAccountID, boundary)
		fixture.Queue(`INSERT INTO bifrost.account_credentials(account_id, version, ciphertext, nonce, master_key_version, active)
			VALUES ($1, 1, $2, $3, 'v1', true)`, legacyAccountID, ciphertext, nonce)
		fixture.Queue(`INSERT INTO bifrost.current_batches(id, requested_at, day_close_at, accounts)
			VALUES ($1, $2, $2, jsonb_build_array($3::text))`, legacyCloseBatch, boundary, legacyAccountID)
		fixture.Queue(`INSERT INTO bifrost.current_runs(batch_id, account_id, wallet, state, observed_at, quantity_complete, payload)
			SELECT $1::uuid, $2::uuid, wallet, 'succeeded', $3::timestamptz, true,
			       jsonb_build_object('ObservedAt', $3::timestamptz, 'Complete', true, 'Mode', CASE WHEN wallet = 'usdm' THEN 'single_asset' ELSE '' END)
			FROM unnest(ARRAY['spot','funding','earn','usdm']) AS scopes(wallet)`, legacyCloseBatch, legacyAccountID, observedAt)
		fixture.Queue(`INSERT INTO bifrost.current_items(batch_id, account_id, wallet, item_key, asset, asset_class, quantity, price_usd, usd_value)
			VALUES ($1, $2, 'spot', 'BNB', 'BNB', 'other', 2, 37.5, 75),
			       ($1, $2, 'funding', 'USDT', 'USDT', 'other', 20, 0.95, 19),
			       ($1, $2, 'usdm', 'USDT', 'USDT', 'other', 5, 0.95, 4.75)`, legacyCloseBatch, legacyAccountID)
		fixture.Queue(`INSERT INTO bifrost.current_positions(batch_id, account_id, wallet, symbol, side, quantity, margin_asset, entry_price, mark_price, unrealized, notional)
			VALUES ($1, $2, 'usdm', 'BTCUSDT', 'LONG', 0.125, 'USDT', 101, 102, 0.125, 12.75),
			       ($1, $2, 'usdm', 'BTCUSDT', 'SHORT', -0.25, 'USDT', 101, 102, -0.25, 25.5)`, legacyCloseBatch, legacyAccountID)
		return tx.SendBatch(ctx, &fixture).Close()
	})
	if err != nil {
		t.Fatalf("prepare populated 024 database: %v", err)
	}
}

func getUpgradeJSON(t *testing.T, handler http.Handler, path string, dst any) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET %s: got HTTP %d", path, response.Code)
	}
	if err := json.Unmarshal(response.Body.Bytes(), dst); err != nil {
		t.Fatalf("GET %s: decode response: %v", path, err)
	}
}

func TestApplyRejectsConcurrentMigration(t *testing.T) {
	pool := upgradeTestPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(ctx, "select pg_advisory_xact_lock(1578283631)"); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, pool); err == nil || !strings.Contains(err.Error(), "holds the migration lock") {
		t.Fatalf("expected immediate contention error, got %v", err)
	}
}
