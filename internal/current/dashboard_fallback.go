package current

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
)

func (s *Service) dashboardFallback(ctx context.Context, anchor time.Time, account string, current AccountMetadata) (*Batch, error) {
	beforeAt, beforeID := anchor, ""
	for {
		var source Batch
		var raw []byte
		// 先排除缺范围、缺观察或缺价的批次，避免反复载入失败账号的历史持仓。
		// Go 再用读取到的原始观察验证完整性。
		err := s.pool.QueryRow(ctx, `
			SELECT b.id::text, b.requested_at, source.metadata
			FROM bifrost.current_batches b
			CROSS JOIN LATERAL (
				SELECT CASE WHEN b.expected_scopes IS NULL THEN $5::jsonb
					ELSE b.expected_scopes -> $1::text END AS metadata
			) source
			WHERE (b.requested_at < $2 OR (b.requested_at = $2 AND b.id < $3::uuid))
			  AND b.accounts ? $1::text
			  AND source.metadata ->> 'provider' = $6
			  AND (source.metadata -> 'scopes') @> $7::jsonb
			  AND (
				SELECT count(*) = jsonb_array_length(source.metadata -> 'scopes')
				  AND max(r.observed_at) - min(r.observed_at) <= $8::interval
				FROM bifrost.current_runs r
				WHERE r.batch_id = b.id AND r.account_id = $1::text::uuid
				  AND (source.metadata -> 'scopes') ? r.wallet
				  AND r.observed_at < $4
				  AND (r.state = 'succeeded' OR (r.state = 'partial' AND r.quantity_complete))
				  AND r.reason IS DISTINCT FROM $9
				  AND NOT EXISTS (
					SELECT 1 FROM bifrost.current_items i
					WHERE (i.batch_id, i.account_id, i.wallet) = (r.batch_id, r.account_id, r.wallet)
					  AND i.quantity <> 0 AND i.price_usd IS NULL
				  )
			  )
			ORDER BY b.requested_at DESC, b.id DESC LIMIT 1`,
			account, beforeAt, optional(beforeID), anchor, legacyAccountMetadata,
			current.Provider, jsonList(current.Scopes), observationWindow, outsideObservationWindow,
		).Scan(&source.ID, &source.At, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		beforeAt, beforeID = source.At, source.ID
		var metadata AccountMetadata
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
		source.Accounts = []string{account}
		source.Expected = scopePlan{account: metadata}
		source.Runs, err = s.loadDashboardSourceRuns(ctx, source.ID, account, metadata.Scopes)
		if err != nil {
			return nil, err
		}
		snapshot, observedAt, _ := source.dashboardSnapshot(account)
		if observedAt.Before(anchor) && holdings.Summarize(snapshot).TotalUSD != nil {
			return &source, nil
		}
	}
}

func (s *Service) loadDashboardSourceRuns(ctx context.Context, batchID, account string, scopes []string) ([]Run, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT wallet, state, COALESCE(reason, ''), payload
		FROM bifrost.current_runs WHERE batch_id=$1 AND account_id=$2 ORDER BY wallet`, batchID, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := make([]Run, 0, len(scopes))
	for rows.Next() {
		var payload []byte
		run := Run{Account: account, BatchID: batchID}
		if err := rows.Scan(&run.Wallet, &run.State, &run.Reason, &payload); err != nil {
			return nil, err
		}
		if !slices.Contains(scopes, run.Wallet) {
			continue
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &run.Result); err != nil {
				return nil, err
			}
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range runs {
		if err := s.loadItems(ctx, batchID, &runs[i]); err != nil {
			return nil, err
		}
	}
	return runs, nil
}
