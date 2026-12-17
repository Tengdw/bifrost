package current

import (
	"context"
	"fmt"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type priceTaskEvidence struct {
	Instrument  string                  `json:"instrument"`
	Scope       priceobservations.Scope `json:"scope"`
	Status      string                  `json:"status"`
	CollectedAt *time.Time              `json:"collectedAt"`
	Price       *taskPrice              `json:"price"`
	Reason      string                  `json:"reason"`
	RetryReason string                  `json:"retryReason"`
	RetryCount  *int                    `json:"retryCount"`
	NextRetryAt *time.Time              `json:"nextRetryAt"`
}

type priceTaskDetail struct {
	priceTaskEvidence
	PreviousSuccess *taskPrice `json:"previousSuccess"`
}

type taskPrice struct {
	PriceUSD       string                     `json:"priceUsd"`
	Source         *string                    `json:"source"`
	SourceSession  *string                    `json:"sourceSession"`
	EquityFallback *collection.EquityFallback `json:"equityFallback"`
	MarketAt       *time.Time                 `json:"marketAt"`
	CollectedAt    *time.Time                 `json:"collectedAt"`
}

// 状态、计数和证据取自同一次读取。旧批次转换及日终补价不属于实采任务。
const priceTaskEvidenceQuery = `
	SELECT p.target_at,p.instrument,q.scope,q.state,COALESCE(q.claim_id::text,''),
		COALESCE(q.reason,''),q.retry_count,COALESCE(q.retry_reason,''),
		failure.attempted_at,quote.reference_price::text,quote.fx_rate::text,COALESCE(quote.inverse,false),
		NULLIF(quote.source,''),quote.source_session,quote.equity_fallback,quote.market_at,quote.collected_at
	FROM bifrost.collection_price_tasks p
	CROSS JOIN LATERAL (VALUES
		('shared',p.state,p.claim_id,p.reason,p.diagnostic_retry_count,p.diagnostic_retry_reason),
		('okx_usdt_fallback',p.okx_fallback_state,p.okx_claim_id,p.okx_fallback_reason,p.okx_retry_count,p.okx_retry_reason)
	) q(scope,state,claim_id,reason,retry_count,retry_reason)
	LEFT JOIN bifrost.price_observation_failures failure ON $1 AND q.state='failed'
		AND failure.instrument=p.instrument AND failure.scope=q.scope AND failure.target_at=p.target_at AND failure.origin='live'
	LEFT JOIN LATERAL (
		SELECT reference_price,fx_rate,inverse,source,source_session,equity_fallback,
			least(market_at,fx_market_at) AS market_at,greatest(received_at,fx_received_at) AS collected_at
		FROM bifrost.price_observations
		WHERE $1 AND instrument=p.instrument AND scope=q.scope AND origin='live'
		  AND target_at <= p.target_at
		  AND ((q.state='succeeded' AND target_at=p.target_at)
		       OR ($2 AND q.state IN ('failed','interrupted') AND target_at<p.target_at))
		ORDER BY target_at DESC LIMIT 1
	) quote ON true`

const priceRoundQuery = priceTaskEvidenceQuery + `
	WHERE p.target_at=(SELECT max(target_at) FROM bifrost.collection_price_tasks) AND q.state IS NOT NULL
	ORDER BY p.instrument, q.scope DESC`

func (s *Service) priceRoundProgress(ctx context.Context, includeDetails bool) (priceRoundProgress, error) {
	var result priceRoundProgress
	if includeDetails {
		details := []priceTaskDetail{}
		result.Details = &details
	}
	rows, err := s.pool.Query(ctx, priceRoundQuery, includeDetails, includeDetails)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		target, row, err := s.readPriceTaskEvidence(rows, includeDetails)
		if err != nil {
			return result, err
		}
		result.TargetAt = &target
		result.collectionCounts.add(row.Status)
		if row.Scope == priceobservations.Shared {
			result.Shared.add(row.Status)
		} else {
			result.OKXFallback.add(row.Status)
		}
		if includeDetails {
			*result.Details = append(*result.Details, row)
		}
	}
	return result, rows.Err()
}

func (s *Service) readPriceTaskEvidence(rows pgx.Rows, includeDetails bool) (time.Time, priceTaskDetail, error) {
	var target time.Time
	var row priceTaskDetail
	var quote taskPrice
	var state, claim string
	var reference, fxRate *string
	var inverse bool
	if err := rows.Scan(&target, &row.Instrument, &row.Scope, &state, &claim,
		&row.Reason, &row.RetryCount, &row.RetryReason, &row.CollectedAt, &reference, &fxRate,
		&inverse, &quote.Source, &quote.SourceSession, &quote.EquityFallback, &quote.MarketAt, &quote.CollectedAt); err != nil {
		return target, row, err
	}
	var phase *string
	if state == "running" {
		if live, _ := s.livePriceProgress(priceProgressKey{claim, row.Scope}); live != nil {
			phase, row.NextRetryAt, row.RetryCount = live.RequestPhase, live.NextRetryAt, &live.RetryCount
			if live.RetryReason != nil {
				row.RetryReason = *live.RetryReason
			}
		}
	}
	row.Status = collectionStatus(state, phase)
	if !includeDetails {
		return target, row, nil
	}
	row.Instrument = instrumentDiagnostic(row.Instrument)
	row.Reason = priceDiagnosticReason(row.Reason)
	row.RetryReason = holdingrequest.DiagnosticCode(row.RetryReason)
	if reference != nil {
		var err error
		quote.PriceUSD, err = taskUSDPrice(*reference, fxRate, inverse)
		if err != nil {
			return target, row, err
		}
		if state == "succeeded" {
			row.Price, row.CollectedAt = &quote, quote.CollectedAt
		} else {
			row.PreviousSuccess = &quote
		}
	}
	return target, row, nil
}

func taskUSDPrice(reference string, fxRate *string, inverse bool) (string, error) {
	price, err := decimal.NewFromString(reference)
	if err != nil {
		return "", fmt.Errorf("read task reference price: %w", err)
	}
	basis := collection.PriceBasis{Price: price, Inverse: inverse}
	if fxRate != nil {
		rate, err := decimal.NewFromString(*fxRate)
		if err != nil {
			return "", fmt.Errorf("read task FX rate: %w", err)
		}
		basis.FX = &collection.FXBasis{Rate: rate}
	}
	return basis.USDPrice().String(), nil
}
