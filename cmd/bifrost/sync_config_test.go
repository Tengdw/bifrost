package main

import (
	"testing"
	"time"
)

func TestSyncTimeoutsReadOverridesAndRejectInvalidValues(t *testing.T) {
	defaults, err := syncTimeouts(func(string) string { return "" })
	if err != nil || defaults.Request != 10*time.Second || defaults.Wallet != 90*time.Second ||
		defaults.Price != time.Minute || defaults.Round != 2*time.Minute || defaults.Backfill != 5*time.Minute {
		t.Fatalf("default timeouts = %+v, error = %v", defaults, err)
	}
	env := map[string]string{
		"BIFROST_SYNC_REQUEST_TIMEOUT": "3s", "BIFROST_SYNC_WALLET_TIMEOUT": "40s",
		"BIFROST_SYNC_PRICE_TIMEOUT": "13s", "BIFROST_SYNC_ROUND_TIMEOUT": "110s",
		"BIFROST_SYNC_BACKFILL_TIMEOUT": "4m",
	}
	lookup := func(name string) string { return env[name] }
	got, err := syncTimeouts(lookup)
	if err != nil || got.Request != 3*time.Second || got.Wallet != 40*time.Second ||
		got.Price != 13*time.Second || got.Round != 110*time.Second || got.Backfill != 4*time.Minute {
		t.Fatalf("timeouts = %+v, error = %v", got, err)
	}
	env["BIFROST_SYNC_PRICE_TIMEOUT"] = "0s"
	if _, err := syncTimeouts(lookup); err == nil {
		t.Fatal("accepted zero timeout")
	}
}
