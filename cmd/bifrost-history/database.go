package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"bifrost/internal/applog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errDatabaseMismatch = errors.New("connected database differs from BIFROST_EXPECT_DATABASE")
	errWorkspaceMode    = errors.New("DATABASE_URL_FILE requires an initialized readonly workspace")
)

func databaseConfig(getenv func(string) string) (*pgxpool.Config, error) {
	path := getenv("DATABASE_URL_FILE")
	dsn := getenv("BIFROST_HISTORY_DATABASE_URL")
	expected := getenv("BIFROST_EXPECT_DATABASE")
	if path != "" && dsn != "" {
		return nil, errors.New("set only one of DATABASE_URL_FILE and BIFROST_HISTORY_DATABASE_URL")
	}
	if path != "" {
		if strings.TrimSpace(expected) == "" {
			return nil, errors.New("BIFROST_EXPECT_DATABASE is required with DATABASE_URL_FILE")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("cannot read DATABASE_URL_FILE")
		}
		dsn = strings.TrimSpace(string(data))
		if dsn == "" {
			return nil, errors.New("DATABASE_URL_FILE is empty")
		}
	} else if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("set DATABASE_URL_FILE or BIFROST_HISTORY_DATABASE_URL to the explicit target database")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid history database configuration")
	}
	if path != "" {
		// 每条文件配置的连接都限制等锁时间，包括钱包锁和账户行锁。
		config.ConnConfig.RuntimeParams["lock_timeout"] = "5s"
	}
	if expected != "" {
		// 每条连接都校验目标，连接池重连时也遵循同一保护。
		config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			return checkDatabase(ctx, conn, expected, path != "")
		}
	}
	return config, nil
}

func checkDatabase(ctx context.Context, conn *pgx.Conn, expected string, requireReadonly bool) error {
	var actual string
	if err := conn.QueryRow(ctx, "SELECT pg_catalog.current_database()").Scan(&actual); err != nil {
		return err
	}
	if actual != expected {
		return errDatabaseMismatch
	}
	if requireReadonly {
		var mode string
		err := conn.QueryRow(ctx, "SELECT mode FROM bifrost.workspace_config WHERE singleton").Scan(&mode)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && mode != "readonly") {
			return errWorkspaceMode
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func openDatabase(ctx context.Context, config *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err == nil {
		err = pool.Ping(ctx)
		if err == nil {
			return pool, nil
		}
		pool.Close()
	}
	for _, target := range []error{errDatabaseMismatch, errWorkspaceMode} {
		if errors.Is(err, target) {
			return nil, target
		}
	}
	return nil, fmt.Errorf("cannot open history database (%s)", applog.FailureReason(err))
}
