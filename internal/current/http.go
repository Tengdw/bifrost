package current

import (
	"bifrost/internal/collection"
	"bifrost/internal/holdings"
	"bifrost/internal/valuation"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"code": code, "message": http.StatusText(status), "requestId": uuid()})
}
func validID(s string) bool { var id pgtype.UUID; return id.Scan(s) == nil && id.Valid }
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/api/v1/valuation" && r.Method == "GET" {
			s.serveValuation(w, r)
			return
		}
		if path == "/api/v1/refresh" && r.Method == "POST" {
			var req struct {
				Accounts []string `json:"accountIds"`
				Wallets  []string `json:"wallets"`
				Scopes   []string `json:"scopes"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				fail(w, 400, "invalid_refresh")
				return
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				fail(w, 400, "invalid_refresh")
				return
			}
			if len(req.Accounts) == 0 {
				fail(w, 400, "accounts_required")
				return
			}
			seen := map[string]bool{}
			for _, a := range req.Accounts {
				if !validID(a) || seen[a] {
					fail(w, 400, "invalid_account")
					return
				}
				seen[a] = true
			}
			if req.Scopes != nil && req.Wallets != nil {
				fail(w, 400, "invalid_scope")
				return
			}
			scopes := req.Wallets
			if req.Scopes != nil {
				scopes = req.Scopes
			}
			if scopes != nil && len(scopes) == 0 {
				fail(w, 400, "wallets_required")
				return
			}
			if !validScopes(scopes) {
				fail(w, 400, "invalid_wallet")
				return
			}
			tasks, err := s.Refresh(r.Context(), req.Accounts, scopes)
			if errors.Is(err, ErrInvalidScope) {
				fail(w, 400, "invalid_wallet")
				return
			}
			if err != nil {
				fail(w, 503, "refresh_failed")
				return
			}
			// 价格任务由独立采集异步创建。仅附上已持久化的工作区轮次，
			// 并限制这次辅助读取的耗时，钱包刷新已受理。
			ctx, cancel := context.WithTimeout(r.Context(), 100*time.Millisecond)
			var priceTarget *time.Time
			err = s.pool.QueryRow(ctx, "SELECT max(target_at) FROM bifrost.collection_price_tasks").Scan(&priceTarget)
			cancel()
			if err != nil {
				priceTarget = nil
			}
			type refreshItem struct {
				Task
				PriceTargetAt *time.Time `json:"priceTargetAt"`
			}
			items := make([]refreshItem, len(tasks))
			for i, task := range tasks {
				items[i] = refreshItem{task, priceTarget}
			}
			reply(w, http.StatusAccepted, items)
			return
		}
		if strings.HasPrefix(path, "/api/v1/sync/") && r.Method == "GET" {
			id := strings.TrimPrefix(path, "/api/v1/sync/")
			if id == "progress" {
				s.serveCollectionProgress(w, r)
				return
			}
			if id == "price-history" {
				s.servePriceHistory(w, r)
				return
			}
			if id == "diagnostics" {
				s.serveDiagnostics(w, r)
				return
			}
			if batch, ok := strings.CutSuffix(id, "/observations"); ok {
				s.serveObservations(w, r, batch)
				return
			}
			if id == "active" {
				tasks, err := s.ActiveStatus(r.Context())
				if err != nil {
					fail(w, 503, "read_failed")
					return
				}
				reply(w, 200, tasks)
				return
			}
			if !validID(id) {
				fail(w, 400, "invalid_batch")
				return
			}
			tasks, err := s.Status(r.Context(), id)
			if err != nil {
				fail(w, 503, "read_failed")
				return
			}
			if len(tasks) == 0 {
				fail(w, 404, "no_batch")
				return
			}
			reply(w, 200, tasks)
			return
		}
		historyPath := path == "/api/v1/performance" || path == "/api/v1/calendar" || strings.HasPrefix(path, "/api/v1/calendar/")
		if r.Method != "GET" || (!historyPath && path != "/api/v1/overview" && path != "/api/v1/holdings" && path != "/api/v1/positions") {
			fail(w, 404, "not_found")
			return
		}
		q := r.URL.Query()
		selected := q["accountIds"]
		seen := map[string]bool{}
		for _, a := range selected {
			if !validID(a) || seen[a] {
				fail(w, 400, "invalid_account")
				return
			}
			seen[a] = true
		}
		if historyPath || (path == "/api/v1/overview" && q.Get("basis") != "latest") {
			s.serveHistory(w, r, selected, s.now())
			return
		}
		allowed := map[string]bool{"accountIds": true}
		if path == "/api/v1/overview" {
			allowed["basis"] = true
			allowed["excludeUnhealthy"] = true
			allowed["accountFallback"] = true
		} else {
			for _, k := range []string{"batchId", "wallet", "scope", "assetClass", "cursor", "limit"} {
				allowed[k] = true
			}
		}
		if path == "/api/v1/holdings" {
			allowed["snapshotStatus"] = true
		}
		if q.Has("snapshotStatus") && q.Get("snapshotStatus") != "true" {
			fail(w, 400, "invalid_query")
			return
		}
		for key, values := range q {
			if !allowed[key] || (key != "accountIds" && len(values) != 1) {
				fail(w, 400, "invalid_query")
				return
			}
		}
		accountFallback := q.Get("accountFallback")
		if q.Has("accountFallback") && accountFallback != "true" && accountFallback != "false" {
			fail(w, 400, "invalid_query")
			return
		}
		excludeUnhealthy := q.Get("excludeUnhealthy")
		if q.Has("excludeUnhealthy") && excludeUnhealthy != "true" && excludeUnhealthy != "false" {
			fail(w, 400, "invalid_query")
			return
		}
		wallet, class := q.Get("wallet"), q.Get("assetClass")
		if q.Has("scope") && q.Has("wallet") {
			fail(w, 400, "invalid_filter")
			return
		}
		if q.Has("scope") {
			wallet = q.Get("scope")
		}
		limit := 50
		if text := q.Get("limit"); text != "" {
			var err error
			limit, err = strconv.Atoi(text)
			if err != nil || limit < 1 || limit > 200 {
				fail(w, 400, "invalid_limit")
				return
			}
		}
		start := 0
		pinned, cursorVersion := "", ""
		if cursor := q.Get("cursor"); cursor != "" {
			raw, e := base64.RawURLEncoding.DecodeString(cursor)
			parts := strings.Split(string(raw), ":")
			if e != nil || len(parts) < 3 || len(parts) > 4 {
				fail(w, 400, "invalid_cursor")
				return
			}
			start, e = strconv.Atoi(parts[1])
			pinned = parts[0]
			if len(parts) == 4 {
				cursorVersion = parts[3]
			}
			if e != nil || start < 0 || !validID(pinned) || parts[2] != queryKey(q) {
				fail(w, 400, "invalid_cursor")
				return
			}
		}
		id := q.Get("batchId")
		if pinned != "" {
			if id != "" && id != pinned {
				fail(w, 400, "invalid_cursor")
				return
			}
			id = pinned
		}
		if id != "" && !validID(id) {
			fail(w, 400, "invalid_batch")
			return
		}
		isolateAccounts := path == "/api/v1/overview" && excludeUnhealthy == "true" && len(selected) == 0
		var b Batch
		var err error
		if isolateAccounts {
			b, err = s.loadDashboardBatch(r.Context())
		} else {
			b, err = s.Load(r.Context(), id, selected)
		}
		if errors.Is(err, ErrRunning) {
			fail(w, 409, "batch_running")
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 404, "no_snapshot")
			return
		}
		if err != nil {
			fail(w, 503, "read_failed")
			return
		}
		if path == "/api/v1/overview" {
			var display *dashboardDisplay
			if accountFallback == "true" {
				value, err := s.dashboardDisplay(r.Context(), b)
				if err != nil {
					fail(w, 503, "read_failed")
					return
				}
				display = &value
			}
			var excluded []string
			if isolateAccounts {
				b.Accounts, excluded = b.HealthyAccounts()
			}
			var overview holdings.LatestOverview
			if s.usesIndependentOverview(b) && !isolateAccounts && accountFallback != "true" {
				snapshots, err := s.readHoldingSnapshots(r.Context(), b, "", false)
				if err != nil {
					logHoldingSnapshotError(r.Context(), err)
					fail(w, 503, "read_failed")
					return
				}
				overview = snapshots.overview(b)
			} else {
				overview = b.Overview()
			}
			reply(w, 200, struct {
				holdings.LatestOverview
				Display            *dashboardDisplay `json:"display,omitempty"`
				StaleWallets       []map[string]any  `json:"staleWallets"`
				ExcludedAccountIDs []string          `json:"excludedAccountIds,omitempty"`
			}{
				LatestOverview: overview, Display: display,
				StaleWallets: b.staleWallets(wallet, class), ExcludedAccountIDs: excluded,
			})
			return
		}
		var snapshots *holdingSnapshots
		if q.Get("snapshotStatus") == "true" {
			status, err := s.readHoldingSnapshots(r.Context(), b, wallet, true)
			if err != nil {
				logHoldingSnapshotError(r.Context(), err)
				fail(w, 503, "read_failed")
				return
			}
			snapshots = &status
		}
		rows := []map[string]any{}
		for _, run := range b.Runs {
			if wallet != "" && wallet != run.Wallet {
				continue
			}
			provider := b.accountMetadata(run.Account).Provider
			if path == "/api/v1/positions" {
				for _, p := range run.Result.Positions {
					row := positionRow(p)
					row["accountId"] = run.Account
					row["provider"] = provider
					row["wallet"] = run.Wallet
					row["observedAt"] = run.Result.ObservedAt
					row["mode"] = run.Result.Mode
					rows = append(rows, row)
				}
				continue
			}
			var valued map[[2]string]*valuation.Holding
			if snapshots != nil {
				valued = make(map[[2]string]*valuation.Holding)
				for _, h := range snapshots.valued[[2]string{run.Account, run.Wallet}] {
					valued[[2]string{h.Key, h.InstrumentKey}] = &h
				}
			}
			actual := make(map[string]bool)
			for _, item := range run.Result.Items {
				actual[item.Key] = true
				if class != "" && class != item.Class {
					continue
				}
				batchValue := item.Value()
				row := map[string]any{"accountId": run.Account, "wallet": run.Wallet, "itemKey": item.Key, "asset": item.Asset, "assetClass": item.Class, "underlyingSymbol": item.Symbol, "quantity": item.Quantity, "observedAt": run.Result.ObservedAt, "components": map[string]string{}}
				row["provider"] = provider
				addAssetMetadata(row, item)
				row["mode"] = run.Result.Mode
				if run.Wallet == "usdm" {
					row["marginAsset"] = item.Asset
				}
				if c := run.Result.Components[item.Key]; c != nil {
					row["components"] = c
				}
				if quote, ok := run.Result.Quotes[item.Key]; ok && item.Price != nil {
					row["price"] = holdingPriceEvidence(item.Price, quote)
				}
				value := batchValue
				if snapshots != nil {
					h := valued[[2]string{item.Key, item.InstrumentKey(provider)}]
					value = snapshots.apply(row, run, provider, item, true, h)
				}
				quality := "complete"
				reasons := []string{}
				if item.ValuationBlockedReason == "" && !item.QuantityUnknown && !holdingPriceNotRequired(item, true) {
					if value == nil {
						quality = "unpriced"
						reasons = append(reasons, item.MissingReason())
						if snapshots != nil && !snapshots.independent && valued[[2]string{item.Key, item.InstrumentKey(provider)}] != nil {
							row["batchMissingPriceReason"] = item.MissingReason()
						}
					} else if batchValue == nil {
						row["batchMissingPriceReason"] = item.MissingReason()
					}
				}
				if !run.Result.Complete {
					if snapshots == nil || !snapshots.independent {
						quality = "partial"
						reasons = append(reasons, run.Result.Reasons...)
					} else {
						for _, reason := range run.Result.Reasons {
							if !collection.IsMissingPriceReason(reason) {
								quality = "partial"
								reasons = append(reasons, reason)
							}
						}
						if snapshots.quantity[[2]string{run.Account, run.Wallet}].State != "succeeded" {
							quality = "partial"
						}
					}
				}
				row["valueUsd"] = value
				row["coverage"] = holdings.Coverage{Quality: quality, Reasons: reasons, AsOf: run.Result.ObservedAt, Accounts: []string{run.Account}}
				rows = append(rows, row)
			}
			if snapshots != nil && snapshots.target != nil && snapshots.quantity[[2]string{run.Account, run.Wallet}].State != "succeeded" {
				rows = append(rows, snapshots.carriedRows(run, provider, class, actual)...)
			}
		}
		if snapshots != nil && snapshots.target != nil && path == "/api/v1/holdings" {
			for _, status := range snapshots.wallets {
				if status.State == "not_collected" {
					run := Run{BatchID: b.ID, Account: status.AccountID, Wallet: status.Wallet}
					rows = append(rows, snapshots.carriedRows(run, b.accountMetadata(run.Account).Provider, class, nil)...)
				}
			}
		}
		rowVersion := ""
		if snapshots != nil && snapshots.target != nil && path == "/api/v1/holdings" {
			var err error
			rowVersion, err = holdingRowVersion(rows)
			if err != nil {
				logHoldingSnapshotError(r.Context(), err)
				fail(w, 503, "read_failed")
				return
			}
		}
		if pinned != "" && cursorVersion != rowVersion {
			fail(w, http.StatusConflict, "holding_rows_changed")
			return
		}
		if start < 0 || start > len(rows) {
			fail(w, 400, "invalid_cursor")
			return
		}
		end := min(start+limit, len(rows))
		var next *string
		if end < len(rows) {
			cursor := fmt.Sprintf("%s:%d:%s", b.ID, end, queryKey(q))
			if rowVersion != "" {
				cursor += ":" + rowVersion
			}
			v := base64.RawURLEncoding.EncodeToString([]byte(cursor))
			next = &v
		}
		response := map[string]any{"items": rows[start:end], "nextCursor": next, "staleWallets": b.staleWallets(wallet, class)}
		if path == "/api/v1/positions" {
			response["positionCoverage"] = b.positionCoverage(wallet)
		}
		if snapshots != nil {
			response["targetAt"], response["quantitySnapshots"] = snapshots.target, snapshots.wallets
			if start == 0 && wallet == "" && class == "" && snapshots.target != nil {
				if snapshots.independent {
					response["overview"] = snapshots.overview(b)
				} else {
					response["overview"] = b.Overview()
				}
			}
		}
		reply(w, 200, response)
	})
}

func (s *Service) usesIndependentOverview(b Batch) bool {
	return s.IndependentSnapshots && b.TargetAt != nil
}

func holdingPriceEvidence(priceUSD *decimal.Decimal, quote collection.Quote) map[string]any {
	price := map[string]any{
		"priceUsd": priceUSD, "source": quote.Source, "pricedAt": quote.PricedAt, "path": quote.Path,
		"verifiedClose": quote.VerifiedClose, "tradingDay": quote.TradingDay, "bidPrice": quote.BidPrice, "askPrice": quote.AskPrice,
	}
	if quote.SourceSession != "" {
		price["sourceSession"] = quote.SourceSession
	}
	if quote.EquityFallback != "" {
		price["equityFallback"] = quote.EquityFallback
	}
	return price
}

func positionRow(p collection.Position) map[string]any {
	row := map[string]any{
		"symbol": p.Symbol, "side": p.Side, "quantity": p.Quantity, "marginAsset": p.MarginAsset,
		"entryPrice": optional(p.EntryPrice), "markPrice": optional(p.MarkPrice),
		"unrealized": optional(p.Unrealized), "notional": optional(p.Notional),
	}
	for k, v := range map[string]string{"positionId": p.PositionID, "marginMode": p.MarginMode, "quantityUnit": p.QuantityUnit} {
		if v != "" {
			row[k] = v
		}
	}
	return row
}

func (r Run) positionCoverage(provider string) map[string]any {
	quality, reason := "complete", r.Result.PositionReason
	var at *time.Time
	if !r.Result.ObservedAt.IsZero() {
		at = &r.Result.ObservedAt
	}
	if at == nil || r.State == "failed" || r.State == "interrupted" || r.Reason == outsideObservationWindow {
		quality, reason = "unavailable", r.Reason
	} else if reason != "" {
		quality = "partial"
	}
	return map[string]any{"accountId": r.Account, "provider": provider, "wallet": r.Wallet, "quality": quality, "reason": optional(reason), "observedAt": at}
}

func (b Batch) positionCoverage(wallet string) []map[string]any {
	coverage := []map[string]any{}
	runs := make(map[[2]string]Run, len(b.Runs))
	for _, run := range b.Runs {
		runs[[2]string{run.Account, run.Wallet}] = run
	}
	for _, account := range b.Accounts {
		metadata := b.accountMetadata(account)
		for _, scope := range metadata.positionScopes() {
			if wallet != "" && wallet != scope {
				continue
			}
			run, ok := runs[[2]string{account, scope}]
			if !ok {
				run = Run{Account: account, Wallet: scope, Reason: "本批未采集此范围"}
			}
			coverage = append(coverage, run.positionCoverage(metadata.Provider))
		}
	}
	return coverage
}

func addAssetMetadata(row map[string]any, item holdings.Item) {
	row["assetKind"] = optional(item.AssetKind)
	row["instrumentId"] = optional(item.InstrumentID)
	row["market"] = optional(item.Market)
	row["quantityUnit"] = optional(item.QuantityUnit)
	row["quoteCurrency"] = optional(item.QuoteCurrency)
	row["priceLocal"] = item.LocalPrice
	row["usdExchangeRate"] = item.USDExchangeRate
	row["fxSource"] = optional(item.FXSource)
	row["fxPricedAt"] = item.FXPricedAt
}
func queryKey(q url.Values) string {
	clone := url.Values{}
	for k, v := range q {
		if k != "cursor" {
			clone[k] = v
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(clone.Encode())))
}

func (b Batch) staleWallets(wallet, class string) []map[string]any {
	out := []map[string]any{}
	for _, r := range b.Runs {
		if r.Stale == nil || (wallet != "" && wallet != r.Wallet) {
			continue
		}
		old := r.Stale
		positions := []map[string]any{}
		for _, pos := range old.Result.Positions {
			positions = append(positions, positionRow(pos))
		}
		items := []map[string]any{}
		values := []*decimal.Decimal{}
		for _, i := range old.Result.Items {
			if class != "" && class != i.Class {
				continue
			}
			values = append(values, i.Value())
			row := map[string]any{"asset": i.Asset, "assetClass": i.Class, "quantity": i.Quantity, "valueUsd": i.Value(), "itemKey": i.Key}
			addAssetMetadata(row, i)
			items = append(items, row)
		}
		out = append(out, map[string]any{"accountId": r.Account, "wallet": r.Wallet, "batchId": old.BatchID, "observedAt": old.Result.ObservedAt, "valueUsd": add(values), "items": items, "reason": r.Reason, "positions": positions})
	}
	return out
}
