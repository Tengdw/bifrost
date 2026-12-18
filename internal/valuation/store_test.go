package valuation_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type fixture struct {
	ctx        context.Context
	pool       *pgxpool.Pool
	accounts   []valuation.AccountScope
	instrument string
	at         time.Time
}

func setup(t *testing.T, wallets ...string) *fixture {
	t.Helper()
	return setupProvider(t, "binance", wallets...)
}

func setupProvider(t *testing.T, provider string, wallets ...string) *fixture {
	t.Helper()
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO bifrost.accounts(id,provider,external_account_id,alias,enabled_from)
		SELECT id,$1,id::text,'synthetic valuation','2026-01-01 UTC' FROM (SELECT gen_random_uuid() id) AS a RETURNING id::text`, provider).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// Namespace synthetic quote keys so reruns and independent tests do not share fixtures.
	return &fixture{ctx: ctx, pool: pool, accounts: []valuation.AccountScope{{AccountID: id, Provider: provider, Wallets: wallets}},
		instrument: id, at: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)}
}

func (f *fixture) holding(asset, value string) quantity.Holding {
	return quantity.Holding{Identity: quantity.Identity{Key: asset, Asset: asset, InstrumentID: f.instrument + ":" + asset},
		Quantity: decimal.RequireFromString(value), Class: "other"}
}

func (f *fixture) wallet(t *testing.T, step int, wallet string, state quantity.State, items ...quantity.Holding) {
	t.Helper()
	f.walletAttempt(t, step, step, 3*time.Second, wallet, state, items...)
}

func (f *fixture) walletAttempt(t *testing.T, step, batch int, offset time.Duration, wallet string, state quantity.State, items ...quantity.Holding) {
	t.Helper()
	at := f.at.Add(time.Duration(step) * 15 * time.Minute)
	observed := at.Add(offset)
	obs := quantity.Observation{Attempt: quantity.Attempt{ID: fmt.Sprintf("12345678-1234-4234-8234-%012d", batch),
		TargetAt: at, FinishedAt: &observed, State: state}, Holdings: items}
	if state == quantity.Complete {
		obs.ObservedAt = &observed
	} else {
		obs.Reason = "synthetic collection failure"
	}
	err := quantity.NewStore(f.pool).Record(f.ctx, quantity.Scope{AccountID: f.accounts[0].AccountID, Provider: f.accounts[0].Provider, Wallet: wallet}, obs)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) quote(t *testing.T, step int, asset, value string) {
	t.Helper()
	at := f.at.Add(time.Duration(step) * 15 * time.Minute)
	o := priceobservations.Observation{Key: priceobservations.Key{Instrument: "instrument:" + f.instrument + ":" + asset,
		Scope: priceobservations.Shared}, TargetAt: at, AttemptedAt: at, Origin: priceobservations.Live}
	if value == "" {
		o.Reason = priceobservations.SourceFailed
	} else {
		q := collection.Quote{Price: decimal.RequireFromString(value), Source: "synthetic", Path: asset + "/USD", PricedAt: at, ReceivedAt: at}
		q = q.WithUSDBasis("synthetic")
		o.Quote = &q
	}
	if _, err := priceobservations.NewStore(f.pool).Write(f.ctx, o); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) read(t *testing.T, step int) valuation.Result {
	t.Helper()
	target := f.at.Add(time.Duration(step) * 15 * time.Minute)
	result, err := valuation.NewStore(f.pool).At(f.ctx, valuation.Request{TargetAt: target, AsOf: target.Add(4 * time.Second), Scopes: f.accounts})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func wantUSD(t *testing.T, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil || got.String() != want {
		t.Fatalf("USD = %v, want %s", got, want)
	}
}

func TestIndependentQuantityAndPriceSources(t *testing.T) {
	f := setup(t, "spot")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "2"))
	f.quote(t, 0, "BTC", "90000")
	f.wallet(t, 1, "spot", quantity.Failed)
	f.quote(t, 1, "BTC", "91000")
	f.wallet(t, 2, "spot", quantity.Complete, f.holding("BTC", "3"))
	f.quote(t, 2, "BTC", "")
	f.wallet(t, 3, "spot", quantity.Failed)
	f.quote(t, 3, "BTC", "")
	f.wallet(t, 4, "spot", quantity.Complete, f.holding("BTC", "4"))
	f.quote(t, 4, "BTC", "92000")

	for step, want := range []struct {
		amount             string
		qtyStep, priceStep int
	}{
		{"180000", 0, 0}, {"182000", 0, 1}, {"273000", 2, 1}, {"273000", 2, 1},
	} {
		result := f.read(t, step)
		wantUSD(t, result.AvailableUSD, want.amount)
		row := result.Accounts[0].Wallets[0].Holdings[0]
		qtyAt := f.at.Add(time.Duration(want.qtyStep)*15*time.Minute + 3*time.Second)
		priceAt := f.at.Add(time.Duration(want.priceStep) * 15 * time.Minute)
		if !row.QuantitySource.SourceAt.Equal(qtyAt) || !row.PriceSource.SourceAt.Equal(priceAt) {
			t.Fatalf("step %d: quantity %+v, price %+v", step, row.QuantitySource, row.PriceSource)
		}
		if step == 0 {
			wantUSD(t, result.StrictUSD, want.amount)
		} else if result.StrictUSD != nil || !result.Estimated {
			t.Fatalf("step %d: %+v", step, result.Totals)
		}
	}
}

func TestCarryLastCompleteDistributionThroughConsecutiveFailures(t *testing.T) {
	f := setup(t, "spot", "earn")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("ETH", "2"))
	f.wallet(t, 0, "earn", quantity.Complete, f.holding("BTC", "1"))
	for step, eth := range []string{"3", "4"} {
		f.wallet(t, step+1, "spot", quantity.Complete, f.holding("BTC", "1"), f.holding("ETH", eth))
		f.wallet(t, step+1, "earn", quantity.Failed)
	}
	f.wallet(t, 3, "spot", quantity.Complete, f.holding("BTC", "1"), f.holding("ETH", "4"))
	f.wallet(t, 3, "earn", quantity.Complete)
	f.quote(t, 0, "BTC", "100")
	f.quote(t, 1, "BTC", "110")
	f.quote(t, 3, "BTC", "120")
	f.quote(t, 0, "ETH", "10")
	f.quote(t, 3, "ETH", "10")

	for step, amount := range []string{"120", "140", "150", "160"} {
		result := f.read(t, step)
		wantUSD(t, result.AvailableUSD, amount)
		if step == 1 || step == 2 {
			earn := result.Accounts[0].Wallets[1].Holdings[0]
			if earn.Asset != "BTC" || earn.QuantitySource.State != valuation.Unverified || !earn.QuantitySource.TargetAt.Equal(f.at) {
				t.Fatalf("step %d used the wrong distribution: %+v", step, earn)
			}
		}
	}
	recovered := f.read(t, 3)
	wantUSD(t, recovered.StrictUSD, "160")
	state, err := quantity.NewStore(f.pool).At(f.ctx, quantity.Scope{AccountID: f.accounts[0].AccountID,
		Provider: "binance", Wallet: "spot"}, f.at.Add(30*time.Minute))
	if err != nil || state.Confirmed == nil || state.Confirmed.Versions[0].Asset != "BTC" {
		t.Fatalf("successful spot observation lost: %+v, %v", state, err)
	}
}

func TestUnknownAndZeroWithoutCompleteDistribution(t *testing.T) {
	f := setup(t, "spot", "earn")
	f.wallet(t, 0, "spot", quantity.Failed)
	f.wallet(t, 0, "earn", quantity.Failed)
	result := f.read(t, 0)
	if result.Quality != "unknown" || result.SubtotalUSD != nil || len(result.Accounts) != 1 {
		t.Fatalf("first failure hid the account or returned zero: %+v", result)
	}

	f.wallet(t, 1, "earn", quantity.Complete, f.holding("BTC", "1"))
	f.wallet(t, 1, "spot", quantity.Failed)
	f.quote(t, 1, "BTC", "110")
	f.wallet(t, 2, "earn", quantity.Failed)
	f.wallet(t, 2, "spot", quantity.Complete, f.holding("BTC", "1"), f.holding("ZERO", "0"))
	result = f.read(t, 2)
	wantUSD(t, result.SubtotalUSD, "110")
	wallets := result.Accounts[0].Wallets
	if result.AvailableUSD != nil || !result.Estimated || wallets[1].Holdings[0].Quantity != nil ||
		wallets[1].Holdings[0].QuantitySource.State != valuation.Unverified {
		t.Fatalf("ambiguous stale balance was treated as confirmed: %+v", result)
	}
	zero := wallets[0].Holdings[1]
	wantUSD(t, zero.ValueUSD, "0")
	if zero.PriceSource.State != valuation.NotNeeded || zero.UnitUSD != nil {
		t.Fatalf("zero required a quote: %+v", zero)
	}
	f.wallet(t, 3, "earn", quantity.Complete)
	f.wallet(t, 3, "spot", quantity.Complete, f.holding("BTC", "1"))
	old := f.read(t, 3000)
	wantUSD(t, old.AvailableUSD, "110")
	if old.StrictUSD != nil || !old.Estimated {
		t.Fatalf("old but traceable values must remain usable: %+v", old)
	}
}

func TestObservationAndMarketMustExistByCutoff(t *testing.T) {
	f := setup(t, "spot")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "2"))
	f.quote(t, 0, "BTC", "10")
	f.wallet(t, 1, "spot", quantity.Complete, f.holding("BTC", "3"))
	target := f.at.Add(15 * time.Minute)
	q := collection.Quote{Price: decimal.NewFromInt(11), Source: "synthetic", Path: "BTC/USD",
		PricedAt: target.Add(2 * time.Second), ReceivedAt: target.Add(2 * time.Second)}
	q = q.WithUSDBasis("synthetic")
	o := priceobservations.Observation{Key: priceobservations.Key{Instrument: "instrument:" + f.instrument + ":BTC",
		Scope: priceobservations.Shared}, TargetAt: target, AttemptedAt: q.ReceivedAt, Origin: priceobservations.Live, Quote: &q}
	if _, err := priceobservations.NewStore(f.pool).Write(f.ctx, o); err != nil {
		t.Fatal(err)
	}
	store := valuation.NewStore(f.pool)
	before, err := store.At(f.ctx, valuation.Request{TargetAt: target, Scopes: f.accounts})
	if err != nil {
		t.Fatal(err)
	}
	wantUSD(t, before.AvailableUSD, "20")
	wantUSD(t, f.read(t, 1).StrictUSD, "33")
}

func TestCarriedContractEquityUsesOnlyOriginalEquityAndFX(t *testing.T) {
	f := setup(t, "usdm")
	record := func(step int, value quantity.Holding) {
		t.Helper()
		at := f.at.Add(time.Duration(step) * 15 * time.Minute)
		obs := quantity.Observation{Attempt: quantity.Attempt{ID: fmt.Sprintf("12345678-1234-4234-8234-%012d", step+100),
			TargetAt: at, ObservedAt: &at, State: quantity.Complete}, Holdings: []quantity.Holding{value},
			Facts: quantity.WalletFacts{Positions: []collection.Position{{Symbol: "BTCUSDT", Quantity: "5",
				MarkPrice: "90000", Unrealized: "20", Notional: "450000"}}}}
		if err := quantity.NewStore(f.pool).Record(f.ctx, quantity.Scope{AccountID: f.accounts[0].AccountID,
			Provider: "binance", Wallet: "usdm"}, obs); err != nil {
			t.Fatal(err)
		}
	}
	record(0, f.holding("USDT", "100"))
	f.quote(t, 0, "USDT", "0.99")
	f.wallet(t, 1, "usdm", quantity.Failed)
	f.quote(t, 1, "USDT", "1.02")
	record(2, f.holding("USD", "105"))
	f.wallet(t, 3, "usdm", quantity.Failed)
	for step, want := range []string{"99", "102", "105", "105"} {
		result := f.read(t, step)
		wantUSD(t, result.AvailableUSD, want)
	}
}

func TestContractDollarTotalAndTransferableBalanceUseSeparateSources(t *testing.T) {
	f := setup(t, "usdm", "funding", "earn")
	f.wallet(t, 0, "usdm", quantity.Complete, f.holding("USD", "1000"))
	f.wallet(t, 0, "funding", quantity.Complete, f.holding("USD", "20"))
	f.wallet(t, 0, "earn", quantity.Complete)

	f.wallet(t, 1, "usdm", quantity.Complete, f.holding("USD", "800"))
	f.wallet(t, 2, "usdm", quantity.Failed)
	for _, step := range []int{1, 2} {
		f.wallet(t, step, "funding", quantity.Complete)
		f.wallet(t, step, "earn", quantity.Failed)
	}

	for i, want := range []valuation.State{valuation.Observed, valuation.Carried} {
		result := f.read(t, i+1)
		wantUSD(t, result.AvailableUSD, "820")
		equity, funding := result.Accounts[0].Wallets[0], result.Accounts[0].Wallets[1]
		wantUSD(t, equity.AvailableUSD, "800")
		if h := equity.Holdings[0]; h.QuantitySource.State != want ||
			h.QuantitySource.SourceAt == nil || !h.QuantitySource.SourceAt.Equal(f.at.Add(15*time.Minute+3*time.Second)) {
			t.Fatalf("net equity source after step %d = %+v", i+1, h.QuantitySource)
		}
		if len(funding.Holdings) != 1 || funding.Holdings[0].QuantitySource.State != valuation.Unverified {
			t.Fatalf("possible transfer lost protection after step %d: %+v", i+1, funding)
		}
	}

	f.wallet(t, 3, "usdm", quantity.Failed)
	f.wallet(t, 3, "funding", quantity.Complete, f.holding("USD", "25"))
	f.wallet(t, 3, "earn", quantity.Failed)
	result := f.read(t, 3)
	wantUSD(t, result.AvailableUSD, "825")
	if h := result.Accounts[0].Wallets[1].Holdings[0]; h.QuantitySource.State != valuation.Observed {
		t.Fatalf("confirmed funding increase used an old balance: %+v", h)
	}
}

func TestObservedCoinEquityChangesWithoutSameAssetTransferRisk(t *testing.T) {
	for _, tc := range []struct{ provider, equityWallet, liquidWallet, unit string }{
		{"binance", "usdm", "spot", ""},
		{"okx", "trading", "funding", "USDT"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			f := setupProvider(t, tc.provider, tc.equityWallet, tc.liquidWallet)
			equity := f.holding("USDT", "100")
			equity.Unit = tc.unit
			for step, amount := range []string{"100", "80", "90"} {
				equity.Quantity = decimal.RequireFromString(amount)
				f.wallet(t, step, tc.equityWallet, quantity.Complete, equity)
				if step < 2 {
					f.wallet(t, step, tc.liquidWallet, quantity.Complete)
				} else {
					f.wallet(t, step, tc.liquidWallet, quantity.Failed)
				}
				f.quote(t, step, "USDT", "1.02")
			}
			f.wallet(t, 3, tc.equityWallet, quantity.Failed)
			f.wallet(t, 3, tc.liquidWallet, quantity.Failed)
			f.quote(t, 3, "USDT", "1.01")

			for i, want := range []struct {
				usd   string
				state valuation.State
			}{
				{"81.6", valuation.Observed}, {"91.8", valuation.Observed}, {"90.9", valuation.Carried},
			} {
				equity := f.read(t, i+1).Accounts[0].Wallets[0]
				wantUSD(t, equity.AvailableUSD, want.usd)
				if source := equity.Holdings[0].QuantitySource; source.State != want.state {
					t.Fatalf("step %d net equity source = %+v", i+1, source)
				}
			}
		})
	}
}

func TestCoinEquityTransferWithoutCompleteDistribution(t *testing.T) {
	for _, tc := range []struct{ provider, equityWallet, liquidWallet, unit string }{
		{"binance", "usdm", "spot", ""},
		{"okx", "trading", "funding", "USDT"},
	} {
		for _, direction := range [][2]string{{tc.equityWallet, tc.liquidWallet}, {tc.liquidWallet, tc.equityWallet}} {
			from, to := direction[0], direction[1]
			t.Run(tc.provider+"/"+from+"_to_"+to, func(t *testing.T) {
				f := setupProvider(t, tc.provider, from, to)
				coin := f.holding("USDT", "100")
				coin.Unit = tc.unit
				f.wallet(t, 0, from, quantity.Complete, coin)
				f.wallet(t, 0, to, quantity.Failed)
				for _, step := range []int{1, 2} {
					f.wallet(t, step, from, quantity.Failed)
					f.wallet(t, step, to, quantity.Complete, coin)
					f.quote(t, step, "USDT", "1.02")
					result := f.read(t, step)
					wantUSD(t, result.SubtotalUSD, "102")
					wallets := result.Accounts[0].Wallets
					if h := wallets[0].Holdings[0]; result.AvailableUSD != nil || h.Quantity != nil ||
						h.QuantitySource.State != valuation.Unverified {
						t.Fatalf("step %d treated a possible transfer as confirmed: %+v", step, result)
					}
					if h := wallets[1].Holdings[0]; h.QuantitySource.State != valuation.Observed {
						t.Fatalf("step %d lost confirmed recipient quantity: %+v", step, h)
					}
				}
			})
		}
	}
}

func TestHistoryUsesEligibleBackfillAndKeepsQuantityCarry(t *testing.T) {
	f := setup(t, "spot")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "2"))
	f.quote(t, 0, "BTC", "90")
	f.wallet(t, 1, "spot", quantity.Failed)
	f.quote(t, 1, "BTC", "")
	target := f.at.Add(15 * time.Minute)
	received := target.Add(48 * time.Hour)
	q := collection.Quote{Price: decimal.NewFromInt(95), Source: "synthetic day close", Path: "BTC/USD",
		PricedAt: target, ReceivedAt: received}
	q = q.WithUSDBasis("synthetic")
	o := priceobservations.Observation{Key: priceobservations.Key{Instrument: "instrument:" + f.instrument + ":BTC",
		Scope: priceobservations.Shared}, TargetAt: target, AttemptedAt: received, Origin: priceobservations.Backfill, Quote: &q}
	if _, err := priceobservations.NewStore(f.pool).Write(f.ctx, o); err != nil {
		t.Fatal(err)
	}
	result := f.read(t, 1)
	wantUSD(t, result.AvailableUSD, "190")
	row := result.Accounts[0].Wallets[0].Holdings[0]
	if row.QuantitySource.State != valuation.Carried || row.PriceSource.State != valuation.Backfilled ||
		row.PriceSource.Reason != "" || !row.PriceSource.ReceivedAt.Equal(received) {
		t.Fatalf("backfill erased quantity diagnostics or lost its receipt time: %+v", row)
	}
}

func TestCarryDistributionWhenPreviouslyEmptyWalletCannotConfirmTransfer(t *testing.T) {
	f := setup(t, "spot", "earn")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "1"))
	f.wallet(t, 0, "earn", quantity.Complete)
	for _, step := range []int{1, 2} {
		f.wallet(t, step, "spot", quantity.Complete)
		f.wallet(t, step, "earn", quantity.Failed)
	}
	f.quote(t, 1, "BTC", "110")

	for _, step := range []int{1, 2} {
		result := f.read(t, step)
		wantUSD(t, result.AvailableUSD, "110")
		wantUSD(t, result.SubtotalUSD, "110")
		spot := result.Accounts[0].Wallets[0]
		if result.StrictUSD != nil || len(spot.Holdings) != 1 ||
			spot.Holdings[0].QuantitySource.State != valuation.Unverified ||
			spot.Holdings[0].QuantitySource.Reason != "cross_wallet_distribution_unverified" {
			t.Fatalf("step %d treated a possible transfer as confirmed: %+v", step, result)
		}
	}

	f.wallet(t, 3, "spot", quantity.Complete)
	f.wallet(t, 3, "earn", quantity.Complete, f.holding("BTC", "1"))
	f.quote(t, 3, "BTC", "120")
	result := f.read(t, 3)
	wantUSD(t, result.StrictUSD, "120")
	earn := result.Accounts[0].Wallets[1]
	if len(earn.Holdings) != 1 || earn.Holdings[0].QuantitySource.State != valuation.Observed {
		t.Fatalf("confirmed distribution did not replace the baseline: %+v", earn)
	}
}

func TestPartialBatchesInSameSlotDoNotFormCompleteDistribution(t *testing.T) {
	f := setup(t, "spot", "earn")
	f.wallet(t, 0, "spot", quantity.Complete)
	f.wallet(t, 0, "earn", quantity.Complete, f.holding("BTC", "1"))

	f.walletAttempt(t, 1, 10, time.Second, "spot", quantity.Failed)
	f.walletAttempt(t, 1, 10, time.Second, "earn", quantity.Complete, f.holding("BTC", "1"))
	f.walletAttempt(t, 1, 11, 3*time.Second, "spot", quantity.Complete, f.holding("BTC", "1"))
	f.walletAttempt(t, 1, 11, 3*time.Second, "earn", quantity.Failed)
	f.quote(t, 1, "BTC", "100")

	result := f.read(t, 1)
	wantUSD(t, result.AvailableUSD, "100")
	earn := result.Accounts[0].Wallets[1].Holdings[0]
	if result.StrictUSD != nil || earn.QuantitySource.State != valuation.Unverified ||
		!earn.QuantitySource.TargetAt.Equal(f.at) {
		t.Fatalf("valuation lost the complete distribution: %+v", result)
	}

	f.wallet(t, 2, "spot", quantity.Complete, f.holding("BTC", "1"))
	f.wallet(t, 2, "earn", quantity.Complete)
	f.quote(t, 2, "BTC", "120")
	wantUSD(t, f.read(t, 2).StrictUSD, "120")
}

func TestValidClosingQuoteRemainsNormalOverWeekend(t *testing.T) {
	f := setup(t, "funding")
	f.at = time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	item := f.holding("EQ_MU", "2")
	item.Class = "us_equity"
	f.wallet(t, 0, "funding", quantity.Complete, item)
	closeAt := time.Date(2026, 3, 6, 21, 0, 0, 0, time.UTC)
	quote := (collection.Quote{Price: decimal.NewFromInt(90), Source: "synthetic close", Path: "MU/USD",
		PricedAt: closeAt, ReceivedAt: closeAt, VerifiedClose: true, TradingDay: "2026-03-06"}).WithUSDBasis("us_equity")
	_, err := priceobservations.NewStore(f.pool).Write(f.ctx, priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "instrument:" + item.InstrumentID, Scope: priceobservations.Shared},
		TargetAt: closeAt, AttemptedAt: closeAt, Origin: priceobservations.Live, Quote: &quote,
	})
	if err != nil {
		t.Fatal(err)
	}
	result := f.read(t, 0)
	source := result.Accounts[0].Wallets[0].Holdings[0].PriceSource
	if source.State != valuation.Observed || source.Reason != "" || source.SourceAt == nil || !source.SourceAt.Equal(closeAt) {
		t.Fatalf("valid weekend close should remain normal with its original time: %+v", source)
	}
	wantUSD(t, result.AvailableUSD, "180")
	if result.StrictUSD != nil {
		t.Fatalf("weekend valuation from the prior target counted as strict: %v", result.StrictUSD)
	}
}

func TestConfirmedBinanceEquitySaleSurvivesFailureInAnotherWallet(t *testing.T) {
	f := setup(t, "funding", "earn")
	f.at = time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	stock := f.holding("EQ_AAPL", "2")
	stock.Class = "us_equity"
	f.wallet(t, 0, "funding", quantity.Complete, stock)
	f.wallet(t, 0, "earn", quantity.Complete)
	closeAt := time.Date(2026, 3, 6, 21, 0, 0, 0, time.UTC)
	quote := (collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic close", Path: "AAPL/USD",
		PricedAt: closeAt, ReceivedAt: closeAt, VerifiedClose: true, TradingDay: "2026-03-06"}).WithUSDBasis("us_equity")
	if _, err := priceobservations.NewStore(f.pool).Write(f.ctx, priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "instrument:" + stock.InstrumentID, Scope: priceobservations.Shared},
		TargetAt: closeAt, AttemptedAt: closeAt, Origin: priceobservations.Live, Quote: &quote,
	}); err != nil {
		t.Fatal(err)
	}
	wantUSD(t, f.read(t, 0).AvailableUSD, "200")

	f.wallet(t, 1, "funding", quantity.Complete, f.holding("USD", "200"))
	f.wallet(t, 1, "earn", quantity.Failed)
	result := f.read(t, 1)
	wantUSD(t, result.AvailableUSD, "200")
	funding := result.Accounts[0].Wallets[0]
	wantUSD(t, funding.AvailableUSD, "200")
	for _, holding := range funding.Holdings {
		if holding.Asset == stock.Asset && holding.Quantity != nil && holding.Quantity.IsZero() &&
			holding.QuantitySource.State == valuation.Observed {
			return
		}
	}
	t.Fatal("confirmed equity liquidation is missing from funding")
}

func TestWeekendCloseCarryRetainsNewFailure(t *testing.T) {
	f := setup(t, "funding")
	stock := f.holding("EQ_MU", "2")
	stock.Class = "us_equity"
	for step := range 3 {
		f.wallet(t, step, "funding", quantity.Complete, stock)
	}
	closeAt := time.Date(2026, 1, 30, 21, 0, 0, 0, time.UTC)
	validBefore := f.at.Add(30 * time.Minute)
	q := (collection.Quote{Price: decimal.NewFromInt(100), Source: "longbridge-daily-close", Path: "MU/USD",
		PricedAt: closeAt, ReceivedAt: f.at, VerifiedClose: true, TradingDay: "2026-01-30", ValidBefore: validBefore}).WithUSDBasis("us_equity")
	key := priceobservations.Key{Instrument: "instrument:" + stock.InstrumentID, Scope: priceobservations.Shared}
	store := priceobservations.NewStore(f.pool)
	next := f.at.Add(15 * time.Minute)
	attempt := next.Add(time.Second)
	for _, obs := range []priceobservations.Observation{
		{Key: key, TargetAt: f.at, AttemptedAt: f.at, Origin: priceobservations.Live, Quote: &q},
		{Key: key, TargetAt: next, AttemptedAt: attempt, Origin: priceobservations.Live, Reason: priceobservations.TimedOut},
	} {
		if _, err := store.Write(f.ctx, obs); err != nil {
			t.Fatal(err)
		}
	}
	previous := f.read(t, 0)
	wantUSD(t, previous.StrictUSD, "200")
	if src := previous.Accounts[0].Wallets[0].Holdings[0].PriceSource; src.State != valuation.Observed || src.Reason != "" {
		t.Fatalf("original observation changed: %+v", src)
	}
	current := f.read(t, 1)
	wantUSD(t, current.AvailableUSD, "200")
	src := current.Accounts[0].Wallets[0].Holdings[0].PriceSource
	if src.State != valuation.Carried || src.Reason != "price_source_timeout" || !src.VerifiedClose ||
		!src.TargetAt.Equal(f.at) || !src.SourceAt.Equal(closeAt) || !src.AttemptedAt.Equal(attempt) ||
		src.ValidBefore == nil || !src.ValidBefore.Equal(validBefore) || current.StrictUSD != nil {
		t.Fatalf("carried close lost original quote or new failure: %+v", src)
	}
	expired := f.read(t, 2)
	if expired.AvailableUSD != nil || expired.Accounts[0].Wallets[0].Holdings[0].PriceSource.State != valuation.Unknown {
		t.Fatalf("expired close was carried past its verified cutoff: %+v", expired)
	}
}
