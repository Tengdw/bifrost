package current

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestSyntheticBrokerCollection(t *testing.T) {
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	first, second := uuid(), uuid()
	metadata := scopePlan{
		first:  {Provider: "synthetic_a", Scopes: []string{"brokerage", "cash_sweep"}},
		second: {Provider: "synthetic_b", Scopes: []string{"portfolio"}},
	}
	t.Cleanup(func() {
		fixtureCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		accounts := []string{first, second}
		for _, table := range []string{"current_items", "current_positions", "current_runs", "current_batches", "accounts"} {
			predicate := "account_id::text=ANY($1)"
			switch table {
			case "current_batches":
				predicate = "accounts ?| $1::text[]"
			case "accounts":
				predicate = "id::text=ANY($1)"
			}
			if _, err := pool.Exec(fixtureCtx, "DELETE FROM bifrost."+table+" WHERE "+predicate, accounts); err != nil {
				t.Error(err)
			}
		}
	})
	for account, m := range metadata {
		if _, err := pool.Exec(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
			VALUES($1,$2,'sample-account','synthetic',now()-interval '1 minute')`, account, m.Provider); err != nil {
			t.Fatal(err)
		}
	}

	// 测试适配器提供原币报价和已验证的休市收盘，核心统一换算并保存 USD 值。
	collect := func(ctx context.Context, account, scope string, _ *collection.PriceBook) (collection.Result, error) {
		at := BatchTime(ctx)
		closeAt := at.Add(-48 * time.Hour)
		fx := decimal.RequireFromString("0.125")
		r := collection.Result{ObservedAt: at, Complete: true, Quotes: make(map[string]collection.Quote)}
		add := func(key, asset, kind, instrument, market, currency, unit string, quantity, price int64) {
			local := decimal.NewFromInt(price)
			item := holdings.Item{Wallet: scope, Key: key, Asset: asset, AssetKind: kind, InstrumentID: instrument,
				Market: market, QuantityUnit: unit, QuoteCurrency: currency, Quantity: decimal.NewFromInt(quantity), LocalPrice: &local, Class: "equity"}
			quote := collection.Quote{Price: local, Source: "synthetic market feed", Path: currency + "/USD", PricedAt: closeAt,
				VerifiedClose: true, TradingDay: closeAt.In(beijing).Format(dateLayout)}
			if kind == "cash" {
				item.Class = "other"
				quote.PricedAt, quote.VerifiedClose, quote.TradingDay = at, false, ""
			}
			if currency == "HKD" {
				item.USDExchangeRate, item.FXSource, item.FXPricedAt = &fx, "synthetic FX", &at
			}
			r.Items = append(r.Items, item)
			r.Quotes[item.Key] = quote
		}
		switch {
		case account == first && scope == "brokerage":
			add("cash", "HKD", "cash", "", "", "HKD", "currency", 780, 1)
			add("hk", "0005", "security", "", "XHKG", "HKD", "shares", 2, 40)
			add("sg", "0005", "security", "", "XSES", "USD", "shares", 1, 20)
			add("mapped", "0700", "security", "ISIN:KYG875721634", "XHKG", "HKD", "shares", 1, 80)
			r.PositionReason = "simulated position endpoint failure"
		case account == first && scope == "cash_sweep":
		case account == second && scope == "portfolio":
			add("hk", "0005", "security", "", "XHKG", "HKD", "shares", 1, 80)
			add("mapped", "700.HK", "security", "ISIN:KYG875721634", "XHKG", "HKD", "shares", 3, 80)
			r.Positions = []collection.Position{
				{Symbol: "HKD-SWAP", Side: "LONG", MarginMode: "isolated", PositionID: "a", QuantityUnit: "contracts", Quantity: "2", Notional: "500"},
				{Symbol: "HKD-SWAP", Side: "LONG", MarginMode: "isolated", PositionID: "b", QuantityUnit: "contracts", Quantity: "1", Notional: "250"},
			}
		default:
			return collection.Result{}, fmt.Errorf("unexpected scope %s", scope)
		}
		return r, nil
	}
	svc := NewService(ctx, pool, collect)
	svc.Validate = func(context.Context, string) error { return nil }
	svc.LookupAccount = func(_ context.Context, id string) (AccountMetadata, error) { return metadata[id], nil }
	svc.AllAccounts = func(context.Context) ([]string, error) { return []string{first, second}, nil }
	handler := svc.Handler()
	tasks := httptest.NewRecorder()
	accounts := fmt.Sprintf(`"accountIds":[%q,%q]`, first, second)
	handler.ServeHTTP(tasks, httptest.NewRequest(http.MethodPost, "/api/v1/refresh", strings.NewReader("{"+accounts+"}")))
	var started []Task
	if err := json.Unmarshal(tasks.Body.Bytes(), &started); err != nil || tasks.Code != 202 || len(started) != 3 {
		t.Fatalf("unexpected refresh response: %d %s %v", tasks.Code, tasks.Body, err)
	}
	batchID := started[0].Batch
	for {
		status, err := svc.Status(ctx, batchID)
		if err != nil {
			t.Fatal(err)
		}
		complete := 0
		for _, task := range status {
			if task.State == "succeeded" {
				complete++
			} else if task.State != "running" {
				t.Fatalf("unexpected scope status: %+v", task)
			}
		}
		if complete == len(started) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	batch, err := svc.Load(ctx, batchID, []string{first, second})
	if err != nil {
		t.Fatal(err)
	}
	overview := batch.Overview()
	if overview.TotalUSD == nil || overview.TotalUSD.String() != "177.5" || len(overview.Wallets) != 3 {
		t.Fatalf("broker balances and equity must be counted once: %+v", overview)
	}
	codes := map[string]string{}
	for _, row := range overview.Symbols {
		if row.ValueUSD == nil {
			t.Fatalf("missing synthetic symbol value: %+v", row)
		}
		codes[row.Identity] = row.ValueUSD.String()
	}
	if len(codes) != 5 || codes["instrument:ISIN:KYG875721634"] != "40" || codes["asset:synthetic_a:XHKG:0005"] != "10" ||
		codes["asset:synthetic_a:XSES:0005"] != "20" || codes["asset:synthetic_b:XHKG:0005"] != "10" || codes["cash:HKD"] != "97.5" {
		t.Fatalf("incorrect instrument totals: %v", codes)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	selection := "&accountIds=" + first + "&accountIds=" + second
	assertHistoryJSON(t, get("/api/v1/holdings?batchId="+batchID+"&scope=brokerage"+selection),
		`"asset":"0005"`, `"asset":"HKD"`, `"quoteCurrency":"HKD"`, `"priceLocal":"40"`,
		`"usdExchangeRate":"0.125"`, `"quantityUnit":"shares"`, `"verifiedClose":true`, `"valueUsd":"10"`)
	assertHistoryJSON(t, get("/api/v1/positions?batchId="+batchID+selection),
		`"positionId":"a"`, `"positionId":"b"`, `"entryPrice":null`, `"quantityUnit":"contracts"`,
		`"positionCoverage"`, `"reason":"simulated position endpoint failure"`)
	today := batch.At.In(beijing).Format(dateLayout)
	assertHistoryJSON(t, get("/api/v1/calendar/"+today+"?basis=latest&batchId="+batchID+selection),
		`"closingUsd":"177.5"`, `"netFlowUsd":null`, `"pnlUsd":null`)
	slot := batch.At.Truncate(collectionInterval)
	if err := svc.collectPeriod(ctx, slot, slot.Add(observationWindow)); err != nil {
		t.Fatal(err)
	}
	var batchCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM bifrost.current_batches WHERE accounts ?| $1::text[]", []string{first, second}).Scan(&batchCount); err != nil || batchCount != 1 {
		t.Fatalf("scheduler repeated an already observed set of broker scopes: %d %v", batchCount, err)
	}

	// 回放时只使用历史批次声明的范围。这里将同一条合成观测固定到次日边界，
	// 避免测试依赖运行机器恰好处在北京时间午夜窗口。
	boundary := dayStart(batch.At).AddDate(0, 0, 1)
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_batches SET day_close_at=$2 WHERE id=$1`, batchID, boundary); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE bifrost.current_runs SET observed_at=$2 WHERE batch_id=$1`, batchID, boundary); err != nil {
		t.Fatal(err)
	}
	metadata[first] = AccountMetadata{Provider: "synthetic_a", Scopes: []string{"new_scope"}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/calendar/"+today, nil)
	svc.serveHistory(w, req, []string{first, second}, boundary.Add(time.Minute))
	assertHistoryJSON(t, w, `"closingUsd":"177.5"`, `"openingUsd":null`, `"pnlUsd":null`)
}
