package applog

import (
	"context"
	"errors"
	"net"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
)

var sqlState = regexp.MustCompile("^[0-9A-Z]{5}$")

// 错误文本可能包含连接串、签名 URL 或真实数据，只返回受限的诊断码。
func FailureReason(err error) string {
	var pgErr *pgconn.PgError
	var networkErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &pgErr) && sqlState.MatchString(pgErr.Code):
		return "sqlstate_" + pgErr.Code
	case errors.Is(err, pgx.ErrNoRows):
		return "row_missing"
	case errors.Is(err, puddle.ErrClosedPool):
		return "pool_closed"
	case errors.As(err, &networkErr):
		if networkErr.Timeout() {
			return "timeout"
		}
		return "network_error"
	default:
		return "unclassified"
	}
}
