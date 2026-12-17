package current

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

type collectionCounts struct {
	Total        int `json:"total"`
	Succeeded    int `json:"succeeded"`
	Failed       int `json:"failed"`
	Running      int `json:"running"`
	WaitingRetry int `json:"waitingRetry"`
	Queued       int `json:"queued"`
	Interrupted  int `json:"interrupted"`
	Other        int `json:"other"`
}

func (c *collectionCounts) add(state string, phase *string) {
	c.Total++
	switch state {
	case "complete", "succeeded":
		c.Succeeded++
	case "partial", "failed":
		c.Failed++
	case "running":
		switch {
		case phase != nil && *phase == holdingrequest.Waiting:
			c.WaitingRetry++
		case phase != nil && *phase == holdingrequest.Queued:
			c.Queued++
		default:
			c.Running++
		}
	case "interrupted":
		c.Interrupted++
	default:
		c.Other++
	}
}

type collectionRoundProgress struct {
	TargetAt *time.Time `json:"targetAt"`
	collectionCounts
}

type priceRoundProgress struct {
	collectionRoundProgress
	Shared      collectionCounts `json:"shared"`
	OKXFallback collectionCounts `json:"okxFallback"`
}

func (s *Service) serveCollectionProgress(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	selected := query["accountIds"]
	if err != nil || len(query) > 1 || (len(query) != 0 && len(selected) == 0) {
		fail(w, http.StatusBadRequest, "invalid_query")
		return
	}
	seen := make(map[string]bool, len(selected))
	for _, id := range selected {
		if !validID(id) || seen[id] {
			fail(w, http.StatusBadRequest, "invalid_account")
			return
		}
		seen[id] = true
	}
	ctx := r.Context()
	quantity, err := s.quantityRoundProgress(ctx, selected)
	if err != nil {
		collectionProgressReadError(w, r, err)
		return
	}
	prices, err := s.priceRoundProgress(ctx)
	if err != nil {
		collectionProgressReadError(w, r, err)
		return
	}
	reply(w, http.StatusOK, struct {
		Quantity collectionRoundProgress `json:"quantity"`
		Prices   priceRoundProgress      `json:"prices"`
	}{quantity, prices})
}

func collectionProgressReadError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "read collection progress failed", "reason", applog.FailureReason(err))
	fail(w, http.StatusServiceUnavailable, "read_failed")
}

// 同一刻钟可以有多个钱包批次。每个钱包只取该轮最近的尝试，数量确认优先读取独立快照。
func (s *Service) quantityRoundProgress(ctx context.Context, selected []string) (collectionRoundProgress, error) {
	var result collectionRoundProgress
	rows, err := s.pool.Query(ctx, `
		WITH latest AS (
			SELECT COALESCE(b.target_at,b.requested_at) AS target_at
			FROM bifrost.current_batches b JOIN bifrost.current_runs r ON r.batch_id=b.id
			WHERE ($1::uuid[] IS NULL OR r.account_id=ANY($1))
			ORDER BY COALESCE(b.target_at,b.requested_at) DESC LIMIT 1
		)
		SELECT DISTINCT ON (r.account_id,r.wallet)
			latest.target_at,r.batch_id::text,r.account_id::text,r.wallet,
			COALESCE(q.state, CASE WHEN r.quantity_complete THEN 'succeeded' ELSE r.state END)
		FROM latest
		JOIN bifrost.current_batches b ON COALESCE(b.target_at,b.requested_at)=latest.target_at
		JOIN bifrost.current_runs r ON r.batch_id=b.id
		LEFT JOIN bifrost.quantity_observations q ON q.account_id=r.account_id AND q.wallet=r.wallet
			AND q.provider=b.expected_scopes->(r.account_id::text)->>'provider' AND q.observation_id=r.batch_id
		WHERE ($1::uuid[] IS NULL OR r.account_id=ANY($1))
		ORDER BY r.account_id,r.wallet,b.requested_at DESC,b.id DESC`, selected)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var task Task
		if err := rows.Scan(&result.TargetAt, &task.Batch, &task.Account, &task.Wallet, &task.State); err != nil {
			return result, err
		}
		if task.State == "running" {
			// 恢复前可能只有落库的 running，只有进程内已登记的请求能细分阶段。
			if live, ok := s.requestProgress.Load(task.progressKey()); ok {
				task.Progress = live.(holdingrequest.Progress)
			}
		}
		result.add(task.State, task.RequestPhase)
	}
	return result, rows.Err()
}

func (s *Service) priceRoundProgress(ctx context.Context) (priceRoundProgress, error) {
	var result priceRoundProgress
	rows, err := s.pool.Query(ctx, `
		SELECT target_at,state,COALESCE(claim_id::text,''),okx_fallback_state,COALESCE(okx_claim_id::text,'')
		FROM bifrost.collection_price_tasks
		WHERE target_at=(SELECT max(target_at) FROM bifrost.collection_price_tasks)`)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var state, claim, fallbackClaim string
		var fallback *string
		if err := rows.Scan(&result.TargetAt, &state, &claim, &fallback, &fallbackClaim); err != nil {
			return result, err
		}
		s.countPriceTask(&result.collectionCounts, &result.Shared, priceobservations.Shared, state, claim)
		if fallback != nil {
			s.countPriceTask(&result.collectionCounts, &result.OKXFallback, priceobservations.OKXFallback, *fallback, fallbackClaim)
		}
	}
	return result, rows.Err()
}

func (s *Service) countPriceTask(total, scoped *collectionCounts, scope priceobservations.Scope, state, claim string) {
	var phase *string
	if state == "running" {
		if live, _ := s.livePriceProgress(priceProgressKey{claim, scope}); live != nil {
			phase = live.RequestPhase
		}
	}
	total.add(state, phase)
	scoped.add(state, phase)
}
