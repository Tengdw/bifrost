// Package collection defines the observations shared by financial institutions.
package collection

import (
	"time"

	"bifrost/internal/holdings"
)

type Result struct {
	Items            []holdings.Item
	ObservedAt       time.Time
	Complete         bool
	QuantityComplete *bool `json:"quantityComplete,omitempty"`
	Reasons          []string
	Positions        []Position
	Quotes           map[string]Quote
	Components       map[string]map[string]string
	PositionReason   string `json:"positionReason,omitempty"`
	Mode             string
}

// MarkIncomplete records a gap in the account balance or its attribution.
func (r *Result) MarkIncomplete(reason string) {
	complete := false
	r.QuantityComplete = &complete
	r.Complete = false
	r.Reasons = append(r.Reasons, reason)
}

// MissingPrice keeps observed quantities usable even if a price is unavailable.
func (r *Result) MissingPrice(asset string) {
	if r.Complete {
		complete := true
		r.QuantityComplete = &complete
	}
	r.Complete = false
	r.Reasons = append(r.Reasons, asset+" 缺少合格 USD 报价")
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
