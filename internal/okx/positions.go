package okx

import (
	"context"
	"errors"
	"time"

	"bifrost/internal/collection"

	"github.com/shopspring/decimal"
)

const (
	positionsPath             = "/api/v5/account/positions"
	positionsRequestTimeout   = 5 * time.Second
	positionsDeadlineHeadroom = time.Second
)

type positionRow struct {
	InstID, InstType, PosID, PosSide, Pos, PosCcy string
	MgnMode, Ccy, AvgPx, MarkPx, Upl, NotionalUsd string
}

func (c Collector) tradingPositions(ctx context.Context, r *collection.Result) {
	deadline := time.Now().Add(positionsRequestTimeout)
	if batchDeadline, ok := ctx.Deadline(); ok {
		// 仓位明细可单独失败。提前返回，保留本批次已完成的权益核对。
		if latest := batchDeadline.Add(-positionsDeadlineHeadroom); latest.Before(deadline) {
			deadline = latest
		}
	}
	requestCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if requestCtx.Err() != nil {
		r.PositionReason = "OKX 交易仓位明细读取失败"
		return
	}
	var rows []positionRow
	err := c.Client.Get(requestCtx, c.Credentials, positionsPath, nil, &rows)
	if err != nil || rows == nil {
		r.PositionReason = "OKX 交易仓位明细读取失败"
		return
	}
	type positionKey struct{ instrument, side, id string }
	seen := make(map[positionKey]bool, len(rows))
	for _, row := range rows {
		position, err := row.position()
		if err != nil {
			r.PositionReason = "部分 OKX 交易仓位明细无法核验"
			continue
		}
		if position == nil {
			continue
		}
		key := positionKey{position.Symbol, position.Side, position.PositionID}
		if seen[key] {
			r.PositionReason = "部分 OKX 交易仓位明细重复"
			continue
		}
		seen[key] = true
		r.Positions = append(r.Positions, *position)
	}
}

func (row positionRow) position() (*collection.Position, error) {
	quantity, err := decimal.NewFromString(row.Pos)
	if err != nil {
		return nil, errors.New("invalid position quantity")
	}
	if quantity.IsZero() {
		return nil, nil
	}
	if !validIdentity(row.InstID) || !validIdentity(row.PosID) ||
		(row.MgnMode != "cross" && row.MgnMode != "isolated") {
		return nil, errors.New("invalid position identity")
	}
	side := row.PosSide
	if side != "long" && side != "short" && side != "net" {
		return nil, errors.New("invalid position side")
	}
	var unit string
	switch row.InstType {
	case "SWAP", "FUTURES", "OPTION", "EVENTS":
		unit = "contracts"
	case "MARGIN":
		base, quote, ok := splitPair(row.InstID)
		if !ok || base == quote {
			return nil, errors.New("invalid margin position instrument")
		}
		unit = base
		if side == "net" {
			// 杠杆仓位的数量始终为正；交易所通过 posCcy 表示经济方向。
			switch row.PosCcy {
			case base:
				side = "long"
			case quote:
				side = "short"
			default:
				return nil, errors.New("invalid net margin position currency")
			}
		}
	default:
		return nil, errors.New("unknown position instrument type")
	}
	for _, raw := range []string{row.AvgPx, row.MarkPx, row.Upl} {
		if raw != "" {
			if _, err := decimal.NewFromString(raw); err != nil {
				return nil, errors.New("invalid position decimal")
			}
		}
	}
	// 名义美元金额仅作仓位参考，无法按数值存储时留空。
	if _, err := decimal.NewFromString(row.NotionalUsd); err != nil {
		row.NotionalUsd = ""
	}
	return &collection.Position{
		Symbol: row.InstID, PositionID: row.PosID, Side: side, MarginMode: row.MgnMode,
		Quantity: row.Pos, QuantityUnit: unit, MarginAsset: row.Ccy, EntryPrice: row.AvgPx,
		MarkPrice: row.MarkPx, Unrealized: row.Upl, Notional: row.NotionalUsd,
	}, nil
}
