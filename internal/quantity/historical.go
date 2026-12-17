package quantity

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func spliceVersions(ctx context.Context, tx pgx.Tx, scope Scope, seq int64, holdings []Holding) error {
	// 已有的后续确认可能省略了未变余额。插入历史点前先读出该确认的
	// 完整状态，再补足受影响的边界版本。原观察和原版本均保留。
	const adjacent = `SELECT o.id FROM bifrost.quantity_observations o
		JOIN bifrost.quantity_observations anchor ON anchor.id=$4
		WHERE o.account_id=$1 AND o.provider=$2 AND o.wallet=$3 AND o.state='complete'
		  AND (o.target_at,o.observed_at,o.id)`
	readNeighbor := func(order string) (int64, error) {
		var id int64
		err := tx.QueryRow(ctx, adjacent+order, scope.AccountID, scope.Provider, scope.Wallet, seq).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return id, err
	}
	before, err := readNeighbor(`<(anchor.target_at,anchor.observed_at,anchor.id)
		ORDER BY o.target_at DESC,o.observed_at DESC,o.id DESC LIMIT 1`)
	if err != nil {
		return fmt.Errorf("read preceding confirmation: %w", err)
	}
	after, err := readNeighbor(`>(anchor.target_at,anchor.observed_at,anchor.id)
		ORDER BY o.target_at,o.observed_at,o.id LIMIT 1`)
	if err != nil {
		return fmt.Errorf("read following confirmation: %w", err)
	}
	var nextHoldings []Holding
	if after != 0 {
		versions, err := readVersions(ctx, tx, scope, after)
		if err != nil {
			return fmt.Errorf("read following quantities: %w", err)
		}
		for _, version := range versions {
			if version.Present {
				nextHoldings = append(nextHoldings, version.Holding)
			}
		}
	}
	if err := saveVersions(ctx, tx, scope, seq, before, holdings); err != nil {
		return err
	}
	if after == 0 {
		return nil
	}
	return saveVersions(ctx, tx, scope, after, seq, nextHoldings)
}
