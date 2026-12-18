package valuation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"bifrost/internal/accounts"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) Store { return Store{pool: pool} }

type priceKey struct{ instrument, provider, class string }
type priceSelection struct {
	quote   *priceobservations.Observation
	failure *priceobservations.Observation
}

type reader struct {
	tx      pgx.Tx
	prices  map[priceKey]priceSelection
	request Request
}

var ErrInvalidRequest = errors.New("invalid valuation time or account scope")

// At fixes the selection once in a repeatable read transaction. A query error
// aborts the result, while missing observations are represented as unknown.
func (s Store) At(ctx context.Context, request Request) (Result, error) {
	var result Result
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = ReadAt(ctx, tx, request)
		return err
	})
	if err != nil {
		return Result{}, fmt.Errorf("read time-point valuation: %w", err)
	}
	return result, nil
}

// ReadAt uses the caller's snapshot so related collection evidence can be read consistently.
// The caller must use a repeatable-read transaction.
func ReadAt(ctx context.Context, tx pgx.Tx, request Request) (Result, error) {
	if request.AsOf.IsZero() {
		request.AsOf = request.TargetAt
	}
	if request.TargetAt.IsZero() || request.AsOf.Before(request.TargetAt) ||
		(request.Scopes != nil && len(request.AccountIDs) != 0) {
		return Result{}, ErrInvalidRequest
	}
	result := Result{TargetAt: request.TargetAt, AsOf: request.AsOf, Accounts: []Account{}}
	r := reader{tx: tx, prices: make(map[priceKey]priceSelection), request: request}
	scopes := request.Scopes
	if scopes == nil {
		var err error
		scopes, err = r.accountScopes(ctx)
		if err != nil {
			return Result{}, fmt.Errorf("read account scopes: %w", err)
		}
	}
	var portfolio total
	seen := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		if scope.AccountID == "" || scope.Provider == "" || len(scope.Wallets) == 0 || seen[scope.AccountID] {
			return Result{}, ErrInvalidRequest
		}
		wallets := slices.Clone(scope.Wallets)
		slices.Sort(wallets)
		if slices.Contains(wallets, "") || len(slices.Compact(wallets)) != len(scope.Wallets) {
			return Result{}, ErrInvalidRequest
		}
		seen[scope.AccountID] = true
		account, err := r.account(ctx, scope)
		if err != nil {
			return Result{}, fmt.Errorf("value account %s: %w", scope.AccountID, err)
		}
		result.Accounts = append(result.Accounts, account)
		portfolio.addGroup(account.Totals)
	}
	result.Totals = portfolio.result()
	return result, nil
}

func (r reader) accountScopes(ctx context.Context) ([]AccountScope, error) {
	scopeAt := r.request.TargetAt
	if r.request.CurrentScope {
		// 同一刻钟内的新绑定账号也要显示，即使第一次采集失败。
		scopeAt = r.request.AsOf
	}
	rows, err := r.tx.Query(ctx, `
		SELECT a.id::text,a.provider,plan.scopes
		FROM bifrost.accounts a
		LEFT JOIN LATERAL (
			SELECT b.expected_scopes -> a.id::text -> 'scopes' AS scopes
			FROM bifrost.current_batches b
			WHERE b.accounts ? a.id::text AND b.requested_at <= $1
				AND b.expected_scopes -> a.id::text ->> 'provider' = a.provider
				AND b.expected_scopes -> a.id::text -> 'scopes' IS NOT NULL
			ORDER BY b.requested_at DESC,b.id DESC LIMIT 1
		) plan ON true
		WHERE a.enabled_from <= $1 AND (a.disabled_at IS NULL OR a.disabled_at > $1)
			AND (coalesce(cardinality($2::text[]),0)=0 OR a.id::text=ANY($2))
		ORDER BY a.id`, scopeAt, r.request.AccountIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	scopes := []AccountScope{}
	for rows.Next() {
		var scope AccountScope
		if err := rows.Scan(&scope.AccountID, &scope.Provider, &scope.Wallets); err != nil {
			return nil, err
		}
		if scope.Wallets == nil {
			switch scope.Provider {
			case accounts.ProviderBinance:
				scope.Wallets = accounts.BinanceProvider(nil).Wallets
			case accounts.ProviderOKX:
				scope.Wallets = accounts.OKXProvider(nil).Wallets
			default:
				return nil, fmt.Errorf("provider %s has no recorded wallet scope", scope.Provider)
			}
		}
		scopes = append(scopes, scope)
	}
	return scopes, rows.Err()
}

func (r reader) account(ctx context.Context, scope AccountScope) (Account, error) {
	account := Account{AccountID: scope.AccountID, Provider: scope.Provider, Wallets: make([]Wallet, 0, len(scope.Wallets))}
	current, baseline, disputed, err := r.quantityDistribution(ctx, scope)
	if err != nil {
		return Account{}, err
	}
	var totals total
	for i, name := range scope.Wallets {
		wallet, err := r.valueWallet(ctx, scope.Provider, name, current[i], baseline[i], disputed)
		if err != nil {
			return Account{}, err
		}
		account.Wallets = append(account.Wallets, wallet)
		totals.addGroup(wallet.Totals)
	}
	account.Totals = totals.result()
	return account, nil
}

// PriceCandidates includes the last confirmed holdings and any earlier holdings
// still used by valuation. An absent wallet has no independent confirmation.
func (s Store) PriceCandidates(ctx context.Context, scope AccountScope, target, asOf time.Time) (map[string][]holdings.Item, error) {
	items := make(map[string][]holdings.Item, len(scope.Wallets))
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		r := reader{tx: tx, request: Request{TargetAt: target, AsOf: asOf}}
		current, baseline, disputed, err := r.quantityDistribution(ctx, scope)
		if err != nil {
			return err
		}
		for i, wallet := range scope.Wallets {
			if current[i].Confirmed == nil {
				continue
			}
			items[wallet] = nil
			for _, v := range current[i].Confirmed.Versions {
				if v.Present && !v.Quantity.IsZero() {
					h := holdingFrom(v, scope.Provider)
					item := h.item(wallet)
					item.Quantity = v.Quantity
					items[wallet] = append(items[wallet], item)
				}
			}
			if baseline[i] == nil {
				continue
			}
			for _, v := range baseline[i].Versions {
				if !v.Present || v.Quantity.IsZero() {
					continue
				}
				h := holdingFrom(v, scope.Provider)
				if disputed.forHolding(scope.Provider, wallet, h).useBaseline {
					item := h.item(wallet)
					item.Quantity = v.Quantity
					items[wallet] = append(items[wallet], item)
				}
			}
		}
		return nil
	})
	return items, err
}

func (r reader) quantityDistribution(ctx context.Context, scope AccountScope) ([]quantity.WalletState, []*quantity.Snapshot, distributionDisputes, error) {
	current := make([]quantity.WalletState, len(scope.Wallets))
	for i, wallet := range scope.Wallets {
		state, err := r.walletAt(ctx, scope, wallet, r.request.TargetAt)
		if err != nil {
			return nil, nil, nil, err
		}
		current[i] = state
	}
	baseline, err := r.distributionBaseline(ctx, scope, current)
	if err != nil {
		return nil, nil, nil, err
	}
	return current, baseline, disputedAssets(scope, current, baseline), nil
}

func (r reader) walletAt(ctx context.Context, scope AccountScope, wallet string, target time.Time) (quantity.WalletState, error) {
	state, err := quantity.ReadAt(ctx, r.tx, quantity.Scope{AccountID: scope.AccountID, Provider: scope.Provider, Wallet: wallet}, target, r.request.AsOf)
	if err != nil {
		return quantity.WalletState{}, fmt.Errorf("read %s quantities: %w", wallet, err)
	}
	return state, nil
}

func (r reader) distributionBaseline(ctx context.Context, scope AccountScope, current []quantity.WalletState) ([]*quantity.Snapshot, error) {
	baseline := make([]*quantity.Snapshot, len(current))
	if len(current) < 2 {
		return baseline, nil
	}
	fresh := true
	attempt := distributionAttempt(current)
	for _, state := range current {
		if state.Confirmed == nil {
			return baseline, nil
		}
		fresh = fresh && inDistribution(state, attempt)
	}
	if fresh {
		return baseline, nil
	}
	// 同刻钟不同批次的钱包成功不能合成完整分布。按批次选取并读取每个钱包的确切观察。
	var batch string
	err := r.tx.QueryRow(ctx, `SELECT observation_id::text FROM bifrost.quantity_observations
		WHERE account_id=$1 AND provider=$2 AND wallet=ANY($3) AND state='complete'
		  AND target_at <= $4 AND observed_at <= $5
		GROUP BY target_at, observation_id HAVING count(*)=cardinality($3::text[])
		ORDER BY target_at DESC, max(observed_at) DESC, max(id) DESC LIMIT 1`,
		scope.AccountID, scope.Provider, scope.Wallets, r.request.TargetAt, r.request.AsOf).Scan(&batch)
	if errors.Is(err, pgx.ErrNoRows) {
		return baseline, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find complete quantity distribution: %w", err)
	}
	for i, wallet := range scope.Wallets {
		if current[i].Confirmed.Observation.ID == batch {
			baseline[i] = current[i].Confirmed
			continue
		}
		_, baseline[i], err = quantity.ReadRecorded(ctx, r.tx, quantity.Scope{
			AccountID: scope.AccountID, Provider: scope.Provider, Wallet: wallet,
		}, batch)
		if err != nil {
			return nil, fmt.Errorf("read complete %s distribution: %w", wallet, err)
		}
	}
	return baseline, nil
}

func (r reader) price(ctx context.Context, key priceKey) (priceSelection, error) {
	if selected, ok := r.prices[key]; ok {
		return selected, nil
	}
	store := priceobservations.NewStore(r.tx)
	target, asOf := r.request.TargetAt, r.request.AsOf
	var q *priceobservations.Observation
	var err error
	if r.request.CompletedClosing && !r.request.CurrentScope && target.Equal(asOf) && key.class == "us_equity" {
		q, err = store.ClosingEquityQuote(ctx, key.instrument, target)
	} else {
		q, err = store.QuoteAt(ctx, key.instrument, key.provider, key.class, target, asOf)
	}
	if err != nil {
		return priceSelection{}, err
	}
	var failure *priceobservations.Observation
	if q == nil || !q.TargetAt.Equal(target) {
		failure, err = store.FailureAt(ctx, key.instrument, key.provider, target, asOf)
		if err != nil {
			return priceSelection{}, err
		}
	}
	selected := priceSelection{q, failure}
	r.prices[key] = selected
	return selected, nil
}
