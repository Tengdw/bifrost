package current

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/holdingrequest"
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

func collectionStatus(state string, phase *string) string {
	switch state {
	case "complete", "succeeded":
		return "succeeded"
	case "partial", "failed":
		return "failed"
	case "running":
		if phase != nil {
			switch *phase {
			case holdingrequest.Waiting:
				return "waitingRetry"
			case holdingrequest.Queued:
				return "queued"
			}
		}
		return "running"
	case "interrupted":
		return "interrupted"
	default:
		return "other"
	}
}

func (c *collectionCounts) add(status string) {
	c.Total++
	switch status {
	case "succeeded":
		c.Succeeded++
	case "failed":
		c.Failed++
	case "running":
		c.Running++
	case "waitingRetry":
		c.WaitingRetry++
	case "queued":
		c.Queued++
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
	Shared      collectionCounts   `json:"shared"`
	OKXFallback collectionCounts   `json:"okxFallback"`
	Details     *[]priceTaskDetail `json:"details,omitempty"`
}

func (s *Service) serveCollectionProgress(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	selected := query["accountIds"]
	details, validDetails := progressFlag(query, "includePriceDetails")
	pricesOnly, validPricesOnly := progressFlag(query, "pricesOnly")
	quantityOnly, validQuantityOnly := progressFlag(query, "quantityOnly")
	if err != nil || !validDetails || !validPricesOnly || !validQuantityOnly ||
		pricesOnly && (len(selected) != 0 || quantityOnly) || quantityOnly && details {
		fail(w, http.StatusBadRequest, "invalid_query")
		return
	}
	for key := range query {
		if key != "accountIds" && key != "includePriceDetails" && key != "pricesOnly" && key != "quantityOnly" {
			fail(w, http.StatusBadRequest, "invalid_query")
			return
		}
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
	var quantity collectionRoundProgress
	if !pricesOnly {
		quantity, err = s.quantityRoundProgress(ctx, selected)
		if err != nil {
			collectionProgressReadError(w, r, err)
			return
		}
	}
	var prices priceRoundProgress
	if !quantityOnly {
		prices, err = s.priceRoundProgress(ctx, details)
		if err != nil {
			collectionProgressReadError(w, r, err)
			return
		}
	}
	reply(w, http.StatusOK, struct {
		Quantity collectionRoundProgress `json:"quantity"`
		Prices   priceRoundProgress      `json:"prices"`
	}{quantity, prices})
}

func progressFlag(query url.Values, key string) (enabled, valid bool) {
	values, exists := query[key]
	if !exists {
		return false, true
	}
	if len(values) != 1 {
		return false, false
	}
	return values[0] == "true", values[0] == "true" || values[0] == "false"
}

func collectionProgressReadError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "read collection progress failed", "reason", applog.FailureReason(err))
	fail(w, http.StatusServiceUnavailable, "read_failed")
}

// 同一刻钟可以有多个钱包批次。每个钱包只取该轮最近的尝试，数量确认优先读取独立快照。
func (s *Service) quantityRoundProgress(ctx context.Context, selected []string) (collectionRoundProgress, error) {
	var result collectionRoundProgress
	if len(selected) == 0 && s.AllAccounts != nil {
		var err error
		selected, err = s.AllAccounts(ctx)
		if err != nil || len(selected) == 0 {
			return result, err
		}
	}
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
		result.add(collectionStatus(task.State, task.RequestPhase))
	}
	return result, rows.Err()
}
