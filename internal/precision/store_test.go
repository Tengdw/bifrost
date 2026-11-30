package precision

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"bifrost/db/migrations"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRuleJSON(t *testing.T) {
	const tuple = `["BTC","USDT",0,null]`
	var rule Rule
	if err := json.Unmarshal([]byte(tuple), &rule); err != nil {
		t.Fatal(err)
	}
	if rule.Base != "BTC" || rule.Quote != "USDT" || rule.QuantityDigits == nil ||
		*rule.QuantityDigits != 0 || rule.PriceDigits != nil {
		t.Fatalf("unexpected decoded rule: %+v", rule)
	}
	encoded, err := json.Marshal(rule)
	if err != nil || string(encoded) != tuple {
		t.Fatalf("encoded rule = %s, error = %v", encoded, err)
	}
}

func TestSeededConfig(t *testing.T) {
	store := testStore(t)
	config, err := store.Config(t.Context(), "binance")
	if err != nil {
		t.Fatal(err)
	}
	if want := (map[string]int{"USD": 2, "USDT": 2, "USDC": 2}); !reflect.DeepEqual(config.CashDigits, want) {
		t.Fatalf("cash digits = %v, want %v", config.CashDigits, want)
	}
	if want := []string{"USDT", "USDC", "USD", "BTC", "ETH"}; !reflect.DeepEqual(config.HoldingQuotePreference, want) {
		t.Fatalf("quote preference = %v, want %v", config.HoldingQuotePreference, want)
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Markets                json.RawMessage `json:"markets"`
		CashDigits             json.RawMessage `json:"cashDigits"`
		HoldingQuotePreference json.RawMessage `json:"holdingQuotePreference"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.CashDigits) == 0 || len(wire.HoldingQuotePreference) == 0 {
		t.Fatal("cash digits or quote preference absent from config JSON")
	}
	// 原前端目录排序并压缩后的摘要，逐项校验两个市场的完整规则。
	const want = "7c4e66bb38c1cec635499837f2dce65ab7febc93f8667f0ddbf13e94583abf97"
	if got := fmt.Sprintf("%x", sha256.Sum256(wire.Markets)); got != want {
		t.Fatalf("seed digest = %s, want %s", got, want)
	}
	if _, err := store.Config(t.Context(), rand.Text()); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unknown exchange error = %v, want pgx.ErrNoRows", err)
	}
}

func TestSeededOKXConfig(t *testing.T) {
	store := testStore(t)
	config, err := store.Config(t.Context(), "okx")
	if err != nil {
		t.Fatal(err)
	}
	if want := (map[string]int{"USD": 2, "USDT": 2, "USDC": 2}); !reflect.DeepEqual(config.CashDigits, want) {
		t.Fatalf("OKX cash digits = %v, want %v", config.CashDigits, want)
	}
	if want := []string{"USDT", "USDC", "USD", "BTC", "ETH"}; !reflect.DeepEqual(config.HoldingQuotePreference, want) {
		t.Fatalf("OKX quote preference = %v, want %v", config.HoldingQuotePreference, want)
	}
	for _, market := range []string{"spot", "margin", "swap", "futures", "option"} {
		if config.Markets[market] == nil {
			t.Errorf("OKX market %s is missing a rules object", market)
		}
	}
}

func testStore(t *testing.T) Store {
	t.Helper()
	dsn := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// 只保留一个连接，加载器阻塞时的读取或其他市场写入能查出连接占用。
	config.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return Store{Pool: pool}
}

func testExchange(t *testing.T, store Store, markets ...string) string {
	t.Helper()
	exchange := "precision-test-" + rand.Text()
	if _, err := store.Pool.Exec(t.Context(), `
		INSERT INTO bifrost.precision_configs(exchange, cash_digits, holding_quote_preference)
		VALUES ($1, '{"USD":3}', ARRAY['USD'])`, exchange); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := store.Pool.Exec(ctx, "DELETE FROM bifrost.precision_markets WHERE exchange=$1", exchange); err != nil {
			t.Error(err)
		}
		if _, err := store.Pool.Exec(ctx, "DELETE FROM bifrost.precision_configs WHERE exchange=$1", exchange); err != nil {
			t.Error(err)
		}
	})
	for _, market := range markets {
		if _, err := store.Pool.Exec(t.Context(), `
			INSERT INTO bifrost.precision_markets(exchange, market, rules)
			VALUES ($1, $2, '{"OLDUSD":["OLD","USD",3,2]}')`, exchange, market); err != nil {
			t.Fatal(err)
		}
	}
	return exchange
}
