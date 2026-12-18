// Package valuation reads and values independently observed quantities and prices.
package valuation

import (
	"bifrost/internal/collection"
	"time"

	"bifrost/internal/holdings"
	"bifrost/internal/quantity"

	"github.com/shopspring/decimal"
)

type AccountScope struct {
	AccountID string
	Provider  string
	Wallets   []string
}

type Request struct {
	TargetAt time.Time
	// AsOf bounds actual observation and market times. Zero uses TargetAt.
	AsOf time.Time
	// AccountIDs selects accounts enabled at the target. An empty list selects all.
	AccountIDs []string
	// CurrentScope selects accounts enabled at AsOf for the current dashboard.
	// Observation targets are still bounded by TargetAt.
	CurrentScope bool
	// CompletedClosing permits a target-verified live equity quote that arrived after the historical close.
	CompletedClosing bool
	// Scopes pins the caller's recorded account and wallet scope, if supplied.
	Scopes []AccountScope
}

type State string

const (
	Observed   State = "observed"
	Carried    State = "carried"
	Unverified State = "unverified_distribution"
	Backfilled State = "backfilled"
	Unknown    State = "unknown"
	NotNeeded  State = "not_required"
)

type Source struct {
	State          State                     `json:"state"`
	SourceAt       *time.Time                `json:"sourceAt"`
	TargetAt       *time.Time                `json:"targetAt"`
	ObservationID  string                    `json:"observationId,omitempty"`
	Reason         string                    `json:"reason,omitempty"`
	FailureReasons []string                  `json:"failureReasons,omitempty"`
	FailureReason  string                    `json:"failureReason,omitempty"`
	Origin         string                    `json:"origin,omitempty"`
	QuoteSource    string                    `json:"quoteSource,omitempty"`
	QuoteScope     string                    `json:"quoteScope,omitempty"`
	Path           string                    `json:"path,omitempty"`
	MarketAt       *time.Time                `json:"marketAt,omitempty"`
	FXMarketAt     *time.Time                `json:"fxMarketAt,omitempty"`
	ReceivedAt     *time.Time                `json:"receivedAt,omitempty"`
	AttemptedAt    *time.Time                `json:"attemptedAt,omitempty"`
	ValidBefore    *time.Time                `json:"validBefore,omitempty"`
	EquityFallback collection.EquityFallback `json:"equityFallback,omitempty"`
	SourceSession  collection.EquitySession  `json:"sourceSession,omitempty"`
	TradingDay     string                    `json:"tradingDay,omitempty"`
	VerifiedClose  bool                      `json:"verifiedClose,omitempty"`
	QuoteCurrency  string                    `json:"quoteCurrency,omitempty"`
	ReferencePrice *decimal.Decimal          `json:"referencePrice,omitempty"`
	FXCurrency     string                    `json:"fxCurrency,omitempty"`
	FXRate         *decimal.Decimal          `json:"fxRate,omitempty"`
	FXSource       string                    `json:"fxSource,omitempty"`
}

// Totals applies the same coverage rules to wallets, accounts, and the portfolio.
type Totals struct {
	StrictUSD    *decimal.Decimal `json:"strictTotalUsd"`
	AvailableUSD *decimal.Decimal `json:"availableTotalUsd"`
	SubtotalUSD  *decimal.Decimal `json:"pricedSubtotalUsd"`
	Estimated    bool             `json:"estimated"`
	Quality      string           `json:"quality"`
}

type Holding struct {
	quantity.Identity
	Class          string           `json:"assetClass"`
	Symbol         *string          `json:"symbol,omitempty"`
	InstrumentKey  string           `json:"instrumentKey"`
	Quantity       *decimal.Decimal `json:"quantity"`
	UnitUSD        *decimal.Decimal `json:"priceUsd"`
	ValueUSD       *decimal.Decimal `json:"valueUsd"`
	Present        bool             `json:"present"`
	QuantitySource Source           `json:"quantitySource"`
	PriceSource    Source           `json:"priceSource"`
}

type Wallet struct {
	Totals
	Wallet         string    `json:"wallet"`
	QuantitySource Source    `json:"quantitySource"`
	Holdings       []Holding `json:"holdings"`
}

type Account struct {
	Totals
	AccountID string   `json:"accountId"`
	Provider  string   `json:"provider"`
	Wallets   []Wallet `json:"wallets"`
}

type Result struct {
	Totals
	TargetAt time.Time `json:"targetAt"`
	AsOf     time.Time `json:"asOf"`
	Accounts []Account `json:"accounts"`
}

func (h Holding) item(wallet string) holdings.Item {
	return holdings.Item{Wallet: wallet, Key: h.Key, Asset: h.Asset, AssetKind: h.Kind, InstrumentID: h.InstrumentID,
		Market: h.Market, QuantityUnit: h.Unit, Class: h.Class, Symbol: h.Symbol, Price: h.UnitUSD}
}

// Snapshot exposes the same selected sources to the existing breakdown and symbol aggregators.
// Missing wallet coverage and unclear attribution remain visible in the snapshot.
func (a Account) Snapshot(at time.Time) holdings.Snapshot {
	s := holdings.Snapshot{Account: a.AccountID, Provider: a.Provider, At: at, ExpectedScopes: []string{}}
	for _, wallet := range a.Wallets {
		s.ExpectedScopes = append(s.ExpectedScopes, wallet.Wallet)
		if wallet.QuantitySource.State != Unknown {
			s.Wallets = append(s.Wallets, wallet.Wallet)
		}
		for _, holding := range wallet.Holdings {
			item := holding.item(wallet.Wallet)
			if holding.Quantity != nil {
				item.Quantity = *holding.Quantity
			} else {
				item.QuantityUnknown = true
				item.ValuationBlockedReason = "跨钱包数量归属待核实"
			}
			s.Items = append(s.Items, item)
		}
	}
	return s
}
