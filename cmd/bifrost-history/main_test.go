package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bifrost/db/migrations"
	"bifrost/internal/historymigration"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryArguments(t *testing.T) {
	const through = "2025-01-01T00:00:00Z"
	for _, args := range [][]string{
		{}, {"migrate"}, {"verify"}, {"verify", "-all", "-through", through},
		{"verify", "-all=false", "-through", through},
		{"migrate", "-all", "-through="}, {"migrate", "-all", "-limit", "-1"},
		{"verify", "-through", "bad-time"}, {"verify", "-all", "-limit", "1"},
		{"legacy-read", "-all"}, {"migrate", "-limit", "fixture-secret"},
		{"verify", "-fixture-secret"},
	} {
		var output, diagnostics bytes.Buffer
		if code := run(context.Background(), args, &output, &diagnostics); code != 2 || output.Len() != 0 ||
			diagnostics.Len() == 0 || strings.Contains(diagnostics.String(), "fixture-secret") {
			t.Fatalf("args %q: code=%d stdout=%q stderr=%q", args, code, &output, &diagnostics)
		}
	}
}

func TestDatabaseConfig(t *testing.T) {
	const dsn = "postgres://fixture:fixture-secret@localhost/fixture_db"
	path := filepath.Join(t.TempDir(), "fixture-secret-file")
	if err := os.WriteFile(path, []byte(" "+dsn+"\n"), 0400); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(t.TempDir(), "empty-database-url")
	if err := os.WriteFile(emptyPath, []byte(" \n"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path, dsn, expected, diagnostic string
		guard                                 bool
	}{
		{name: "file", path: path, expected: "fixture_db", guard: true},
		{name: "legacy", dsn: dsn},
		{name: "legacy with explicit name", dsn: dsn, expected: "fixture_db", guard: true},
		{name: "no explicit source", diagnostic: "explicit target database"},
		{name: "empty legacy source", dsn: " \t", diagnostic: "explicit target database"},
		{name: "conflict", path: path, dsn: dsn, diagnostic: "set only one"},
		{name: "file without expected", path: path, diagnostic: "BIFROST_EXPECT_DATABASE is required"},
		{name: "unreadable", path: path + "-missing", expected: "fixture_db", diagnostic: "cannot read DATABASE_URL_FILE"},
		{name: "empty file", path: emptyPath, expected: "fixture_db", diagnostic: "DATABASE_URL_FILE is empty"},
		{name: "malformed", dsn: "postgres://fixture:fixture-secret@localhost:invalid/fixture_db", diagnostic: "invalid history database"},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := map[string]string{
				"DATABASE_URL_FILE": test.path, "BIFROST_HISTORY_DATABASE_URL": test.dsn,
				"BIFROST_EXPECT_DATABASE": test.expected,
			}
			cfg, err := databaseConfig(func(name string) string { return env[name] })
			if test.diagnostic != "" {
				if err == nil || !strings.Contains(err.Error(), test.diagnostic) || strings.Contains(err.Error(), "fixture-secret") {
					t.Fatalf("unexpected configuration error: %v", err)
				}
				return
			}
			if err != nil || cfg.ConnConfig.Database != "fixture_db" || (cfg.AfterConnect != nil) != test.guard {
				t.Fatalf("unexpected database configuration: %v", err)
			}
		})
	}
}

func TestHistoryCLIWithIsolatedPostgres(t *testing.T) {
	dsn := os.Getenv("BIFROST_HISTORY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set BIFROST_HISTORY_TEST_DATABASE_URL to a dedicated empty PostgreSQL fixture database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("invalid fixture DSN")
	}
	defer pool.Close()
	var dbName string
	var hasWorkspace bool
	if err := pool.QueryRow(ctx, "SELECT current_database(), to_regnamespace('bifrost') IS NOT NULL").Scan(&dbName, &hasWorkspace); err != nil {
		t.Fatal("cannot open fixture database")
	}
	if hasWorkspace {
		t.Fatal("fixture database already contains a Bifrost workspace")
	}
	if err := migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const (
		early  = "00000000-0000-0000-0000-000000000001"
		future = "00000000-0000-0000-0000-000000000002"
		live   = "00000000-0000-0000-0000-000000000003"
	)
	exec(`INSERT INTO bifrost.current_batches(id,requested_at,accounts,expected_scopes,target_at) VALUES
		($1,'2025-01-01 UTC','[]','{}',NULL),
		($2,'9999-01-01 UTC','[]','{}',NULL),
		($3,'9999-01-02 UTC','[]','{}','9999-01-02 UTC')`, early, future, live)

	invoke := func(wantCode int, wantDiagnostic string, args ...string) string {
		t.Helper()
		var output, diagnostics bytes.Buffer
		code := run(ctx, args, &output, &diagnostics)
		if code != wantCode || diagnostics.String() != wantDiagnostic {
			t.Fatalf("%q: code=%d stdout=%q stderr=%q", args, code, &output, &diagnostics)
		}
		if wantCode == 1 && output.Len() != 0 {
			t.Fatalf("operation ran before target validation: %q", &output)
		}
		return output.String()
	}

	t.Setenv("DATABASE_URL_FILE", "")
	t.Setenv("BIFROST_EXPECT_DATABASE", "")
	t.Setenv("BIFROST_HISTORY_DATABASE_URL", dsn)
	legacyBefore := invoke(0, "", "legacy-read", "-batch", early)

	path := filepath.Join(t.TempDir(), "database-url")
	if err := os.WriteFile(path, []byte(dsn+"\n"), 0400); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL_FILE", path)
	t.Setenv("BIFROST_HISTORY_DATABASE_URL", "")
	t.Setenv("BIFROST_EXPECT_DATABASE", "unrelated_database")
	invoke(1, errDatabaseMismatch.Error()+"\n", "migrate", "-all")
	t.Setenv("BIFROST_EXPECT_DATABASE", dbName)
	invoke(1, errWorkspaceMode.Error()+"\n", "verify", "-all")
	exec("INSERT INTO bifrost.workspace_config(singleton,mode) VALUES(true,'synthetic')")
	invoke(1, errWorkspaceMode.Error()+"\n", "migrate", "-all")
	exec("UPDATE bifrost.workspace_config SET mode='readonly' WHERE singleton")

	checkMigrated := func(output, batch string) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(output), "\n")
		var ref historymigration.BatchRef
		if len(lines) != 2 || json.Unmarshal([]byte(lines[0]), &ref) != nil ||
			ref.ID != batch || lines[1] != `{"convertedBatches":1}` {
			t.Fatalf("unexpected migration output: %s", output)
		}
	}
	checkMigrated(invoke(0, "", "migrate", "-all", "-limit", "1"), early)
	const cutoff = "2025-01-01T00:00:00Z"
	checkVerified := func(output string, want historymigration.Summary, batchID, code string) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(output), "\n")
		var summary historymigration.Summary
		if json.Unmarshal([]byte(lines[len(lines)-1]), &summary) != nil || summary != want {
			t.Fatalf("unexpected verification output: %s", output)
		}
		if code == "" && len(lines) == 1 {
			return
		}
		var finding historymigration.Finding
		if code == "" || len(lines) != 2 || json.Unmarshal([]byte(lines[0]), &finding) != nil ||
			finding.Code != code || finding.ID != batchID {
			t.Fatalf("unexpected findings: %s", output)
		}
	}
	checkVerified(invoke(0, "", "verify", "-through", cutoff), historymigration.Summary{Batches: 1}, "", "")
	allPending := invoke(3, "", "verify", "-all")
	checkVerified(allPending, historymigration.Summary{Batches: 2, Pending: 1}, future, "batch_pending")
	if throughPending := invoke(3, "", "verify", "-through", "9999-02-01T00:00:00Z"); throughPending != allPending {
		t.Fatalf("verify reports differ: all=%s through=%s", allPending, throughPending)
	}
	if output := invoke(0, "", "migrate", "-through", cutoff); output != "{\"convertedBatches\":0}\n" {
		t.Fatalf("cutoff included a future batch: %s", output)
	}
	checkMigrated(invoke(0, "", "migrate", "-all"), future)
	if output := invoke(0, "", "migrate", "-all"); output != "{\"convertedBatches\":0}\n" {
		t.Fatalf("repeated migration converted a batch: %s", output)
	}
	checkVerified(invoke(0, "", "verify", "-all"), historymigration.Summary{Batches: 2}, "", "")
	if legacyAfter := invoke(0, "", "legacy-read", "-batch", early); legacyAfter != legacyBefore {
		t.Fatalf("legacy read changed: before=%s after=%s", legacyBefore, legacyAfter)
	}
	exec("UPDATE bifrost.historical_snapshot_batches SET target_at=target_at + interval '1 second' WHERE batch_id=$1", future)
	withDifference := invoke(3, "", "verify", "-all")
	checkVerified(withDifference, historymigration.Summary{Batches: 2, Differences: 1}, future, "batch_scope_mismatch")
	if throughDifference := invoke(3, "", "verify", "-through", "9999-02-01T00:00:00Z"); throughDifference != withDifference {
		t.Fatalf("verify reports differ: all=%s through=%s", withDifference, throughDifference)
	}
}
