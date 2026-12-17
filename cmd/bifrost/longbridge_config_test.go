package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLongbridgeCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("BIFROST_CONFIG_FILE", path)
	t.Setenv("LONGBRIDGE_APP_KEY", "env-key")
	t.Setenv("LONGBRIDGE_APP_SECRET", "env-secret")
	t.Setenv("LONGBRIDGE_ACCESS_TOKEN", "env-token")
	for _, tc := range []struct {
		json  string
		want  quoteCredentials
		valid bool
	}{
		{`{"database":{}}`, quoteCredentials{"env-key", "env-secret", "env-token"}, true},
		{`{"longbridge":{"appKey":"file-key","appSecret":"file-secret","accessToken":"file-token"}}`, quoteCredentials{"file-key", "file-secret", "file-token"}, true},
		{`{"longbridge":{"appKey":"file-key"}}`, quoteCredentials{}, false},
		{`{"longbridge":20}`, quoteCredentials{}, false},
	} {
		if err := os.WriteFile(path, []byte(tc.json), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := longbridgeCredentials()
		if (err == nil) != tc.valid || got != tc.want {
			t.Fatal("unexpected credential source or validation result")
		}
	}
}

func TestEquityExtendedTradesEffectiveAtConfiguration(t *testing.T) {
	t.Setenv("BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT", "")
	got, err := equityExtendedTradesEffectiveAt()
	if err != nil || !got.IsZero() {
		t.Fatalf("unset activation = %v, %v", got, err)
	}

	t.Setenv("BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT", "2026-12-17T17:15:00+08:00")
	got, err = equityExtendedTradesEffectiveAt()
	if err != nil || got.Format(time.RFC3339) != "2026-12-17T09:15:00Z" {
		t.Fatalf("explicit activation = %v, %v", got, err)
	}

	t.Setenv("BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT", "2026-12-17T17:15:00")
	if _, err := equityExtendedTradesEffectiveAt(); err == nil {
		t.Fatal("accepted activation without a time zone")
	}
}
