package holdingrequest

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresBans struct{ Pool *pgxpool.Pool }

func (s PostgresBans) LoadBans(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.Pool.Query(ctx, "SELECT scope,blocked_until FROM bifrost.holdings_exchange_bans")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bans := make(map[string]time.Time)
	for rows.Next() {
		var scope string
		var until time.Time
		if err := rows.Scan(&scope, &until); err != nil {
			return nil, err
		}
		bans[scope] = until
	}
	return bans, rows.Err()
}

func (s PostgresBans) SaveBan(ctx context.Context, scope string, until time.Time) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO bifrost.holdings_exchange_bans(scope,blocked_until) VALUES($1,$2)
		ON CONFLICT(scope) DO UPDATE SET blocked_until=GREATEST(holdings_exchange_bans.blocked_until,excluded.blocked_until)`, scope, until)
	return err
}

func (s PostgresBans) ClearBan(ctx context.Context, scope string) error {
	_, err := s.Pool.Exec(ctx, "DELETE FROM bifrost.holdings_exchange_bans WHERE scope=$1", scope)
	return err
}
