package main

import (
	"fmt"
	"time"

	"bifrost/internal/holdingrequest"
)

func syncTimeouts(getenv func(string) string) (holdingrequest.Timeouts, error) {
	timeouts := holdingrequest.DefaultTimeouts()
	for _, field := range []struct {
		name string
		dest *time.Duration
	}{
		{"BIFROST_SYNC_REQUEST_TIMEOUT", &timeouts.Request},
		{"BIFROST_SYNC_WALLET_TIMEOUT", &timeouts.Wallet},
		{"BIFROST_SYNC_PRICE_TIMEOUT", &timeouts.Price},
		{"BIFROST_SYNC_ROUND_TIMEOUT", &timeouts.Round},
		{"BIFROST_SYNC_BACKFILL_TIMEOUT", &timeouts.Backfill},
	} {
		if raw := getenv(field.name); raw != "" {
			value, err := time.ParseDuration(raw)
			if err != nil || value <= 0 {
				return holdingrequest.Timeouts{}, fmt.Errorf("%s must be a positive Go duration", field.name)
			}
			*field.dest = value
		}
	}
	return timeouts, nil
}
