package applog

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestOpenArchivesPreviousDayAndRedactsErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bifrost.log")
	const previous = "previous day\n"
	if err := os.WriteFile(path, []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	closeLog, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	if closeAgain, err := Open(path); err == nil {
		closeAgain()
		t.Fatal("second writer acquired lock")
	}
	raw := &pgconn.PgError{Code: "23505", Detail: "private amount", Message: "private signature"}
	slog.Error("write failed", "error", fmt.Errorf("private connection: %w", raw))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil || event["reason"] != "sqlstate_23505" || strings.Contains(string(data), "private") {
		t.Fatal("incorrect error redaction")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.log.gz"))
		// 压缩完成后组件才删除未压缩的备份。
		if len(files) == 1 {
			if _, err := os.Stat(strings.TrimSuffix(files[0], ".gz")); os.IsNotExist(err) {
				f, err := os.Open(files[0])
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				z, err := gzip.NewReader(f)
				if err != nil {
					t.Fatal(err)
				}
				defer z.Close()
				body, err := io.ReadAll(z)
				if err != nil || string(body) != previous {
					t.Fatal("incomplete gzip archive", err)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing compressed archive")
}
