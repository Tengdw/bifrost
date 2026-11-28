package precision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Rule struct {
	Base           string
	Quote          string
	QuantityDigits *int
	PriceDigits    *int
}

func (r Rule) MarshalJSON() ([]byte, error) {
	return json.Marshal([4]any{r.Base, r.Quote, r.QuantityDigits, r.PriceDigits})
}

func (r *Rule) UnmarshalJSON(data []byte) error {
	var tuple []json.RawMessage
	if err := json.Unmarshal(data, &tuple); err != nil {
		return err
	}
	if len(tuple) != 4 {
		return errors.New("precision rule must have four elements")
	}
	var rule Rule
	for i, field := range [4]any{&rule.Base, &rule.Quote, &rule.QuantityDigits, &rule.PriceDigits} {
		if err := json.Unmarshal(tuple[i], field); err != nil {
			return fmt.Errorf("decode precision rule element %d: %w", i, err)
		}
	}
	*r = rule
	return nil
}

type Config struct {
	CashDigits             map[string]int             `json:"cashDigits"`
	HoldingQuotePreference []string                   `json:"holdingQuotePreference"`
	Markets                map[string]map[string]Rule `json:"markets"`
}

type Store struct {
	Pool *pgxpool.Pool
}

// Config returns pgx.ErrNoRows when the exchange has no configuration.
func (s Store) Config(ctx context.Context, exchange string) (Config, error) {
	var config Config
	// 一条查询用同一数据库快照读取展示策略和所有市场规则。
	err := s.Pool.QueryRow(ctx, `
		SELECT cash_digits, holding_quote_preference, COALESCE((
			SELECT jsonb_object_agg(m.market, m.rules)
			FROM bifrost.precision_markets m WHERE m.exchange=c.exchange
		), '{}'::jsonb)
		FROM bifrost.precision_configs c WHERE c.exchange=$1`, exchange).
		Scan(&config.CashDigits, &config.HoldingQuotePreference, &config.Markets)
	if errors.Is(err, pgx.ErrNoRows) {
		return Config{}, pgx.ErrNoRows
	}
	if err != nil {
		return Config{}, fmt.Errorf("read precision config for %s: %w", exchange, err)
	}
	return config, nil
}

func (s Store) marketNames(ctx context.Context, exchange string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT market FROM bifrost.precision_markets WHERE exchange=$1`, exchange)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type marketSchedule struct {
	refreshedAt *time.Time
	retryAt     *time.Time
}

func (s Store) marketSchedule(ctx context.Context, exchange, market string) (marketSchedule, error) {
	var schedule marketSchedule
	err := s.Pool.QueryRow(ctx, `
		SELECT refreshed_at, retry_at FROM bifrost.precision_markets WHERE exchange=$1 AND market=$2`,
		exchange, market).Scan(&schedule.refreshedAt, &schedule.retryAt)
	return schedule, err
}

func (s Store) publish(ctx context.Context, exchange, market string, previousRefresh *time.Time, rules map[string]Rule) error {
	if len(rules) == 0 {
		return errors.New("precision snapshot has no rules")
	}
	// 单实例锁丢失时可能已有新进程发布。条件不匹配时由调度器重读刷新时间。
	_, err := s.Pool.Exec(ctx, `
		UPDATE bifrost.precision_markets SET rules=$3, refreshed_at=$4, retry_at=NULL
		WHERE exchange=$1 AND market=$2 AND refreshed_at IS NOT DISTINCT FROM $5`,
		exchange, market, rules, time.Now(), previousRefresh)
	return err
}

func (s Store) deferRefresh(ctx context.Context, exchange, market string, previousRefresh *time.Time, retryAt time.Time) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE bifrost.precision_markets SET retry_at=GREATEST(retry_at, $3)
		WHERE exchange=$1 AND market=$2 AND refreshed_at IS NOT DISTINCT FROM $4`,
		exchange, market, retryAt, previousRefresh)
	return err
}
