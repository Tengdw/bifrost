package current

import (
	"context"
	"errors"

	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
)

// 全部账号看板使用同一次观测。绑定或重采单个账号时，保留最近的组合批次和它的观察时间。
func (s *Service) loadDashboardBatch(ctx context.Context) (Batch, error) {
	if s.AllAccounts == nil {
		return s.loadBatch(ctx, "", nil)
	}
	accounts, err := s.AllAccounts(ctx)
	if err != nil {
		return Batch{}, err
	}
	if len(accounts) == 0 {
		return Batch{}, pgx.ErrNoRows
	}
	// 钱包筛选对一次请求中的所有账号生效。检查批内是否尝试过每种应采钱包，
	// 单个账号缺失某个钱包或执行失败仍交给账号隔离处理。
	var batchID string
	err = s.pool.QueryRow(ctx, `
		SELECT b.id::text FROM bifrost.current_batches b
		WHERE b.accounts ?| $1::text[]
		  AND NOT EXISTS (
		    SELECT 1 FROM bifrost.accounts a
		    WHERE a.id::text = ANY($1::text[]) AND a.enabled_from <= b.requested_at
		      AND NOT (b.accounts ? a.id::text)
		  )
		  AND (b.day_close_at IS NOT NULL OR NOT EXISTS (
		    SELECT 1 FROM jsonb_array_elements_text(b.accounts) AS participant(id)
		    CROSS JOIN LATERAL jsonb_array_elements_text(
		      COALESCE(b.expected_scopes -> participant.id -> 'scopes', $2::jsonb)
		    ) AS scope(wallet)
		    WHERE participant.id = ANY($1::text[])
		      AND NOT EXISTS (
		        SELECT 1 FROM bifrost.current_runs r
		        WHERE r.batch_id=b.id AND r.account_id::text=ANY($1::text[]) AND r.wallet=scope.wallet
		      )
		  ))
		ORDER BY b.requested_at DESC, b.id DESC LIMIT 1`, accounts, jsonList(holdings.WalletNames)).Scan(&batchID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Batch{}, err
	}
	// 尚无组合批次时仍展示最近一次实际采集的覆盖范围。
	return s.loadBatch(ctx, batchID, accounts)
}
