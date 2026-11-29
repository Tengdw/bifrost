package main

import (
	"os"
	"path/filepath"
	"testing"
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
