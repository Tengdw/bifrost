// Package collection defines the observations shared by financial institutions.
package collection

import (
	"slices"
	"strings"
	"time"

	"bifrost/internal/holdings"
)

const (
	OKXFlexibleEarnBalanceInvalid   = "okx_flexible_earn_balance_invalid"
	OKXFixedEarnPrincipalUnverified = "okx_fixed_earn_principal_unverified"
)

type Result struct {
	Items                []holdings.Item
	ObservedAt           time.Time
	Complete             bool
	QuantityComplete     *bool `json:"quantityComplete,omitempty"`
	Reasons              []string
	QuantityFailureCodes []string
	Positions            []Position
	Quotes               map[string]Quote
	Components           map[string]map[string]string
	PositionReason       string `json:"positionReason,omitempty"`
	Mode                 string
}

// MarkIncomplete records a gap in the account balance or its attribution.
func (r *Result) MarkIncomplete(reason string) {
	complete := false
	r.QuantityComplete = &complete
	r.Complete = false
	r.Reasons = append(r.Reasons, reason)
}

// MarkIncompleteWithCode keeps the durable classification alongside the collection evidence.
func (r *Result) MarkIncompleteWithCode(code, reason string) {
	r.MarkIncomplete(reason)
	r.AddQuantityFailureCode(code)
}

func (r *Result) AddQuantityFailureCode(code string) {
	if !slices.Contains(r.QuantityFailureCodes, code) {
		r.QuantityFailureCodes = append(r.QuantityFailureCodes, code)
	}
}

const missingPriceSuffix = " 缺少合格 USD 报价"

// IsMissingPriceReason identifies the wallet-level reason written by MissingPrice.
func IsMissingPriceReason(reason string) bool {
	return strings.HasSuffix(reason, missingPriceSuffix)
}

// MissingPriceReason returns the collection reason for an unpriced asset.
func MissingPriceReason(asset string) string {
	return asset + missingPriceSuffix
}

// MissingPrice keeps observed quantities usable even if a price is unavailable.
func (r *Result) MissingPrice(asset string) {
	if r.Complete {
		complete := true
		r.QuantityComplete = &complete
	}
	r.Complete = false
	r.Reasons = append(r.Reasons, MissingPriceReason(asset))
}

type Position struct {
	PositionID   string `json:"positionId,omitempty"`
	MarginMode   string `json:"marginMode,omitempty"`
	QuantityUnit string `json:"quantityUnit,omitempty"`
	Symbol       string `json:"symbol"`
	Side         string `json:"side"`
	Quantity     string `json:"quantity"`
	MarginAsset  string `json:"marginAsset"`
	EntryPrice   string `json:"entryPrice"`
	MarkPrice    string `json:"markPrice"`
	Unrealized   string `json:"unrealized"`
	Notional     string `json:"notional"`
}
