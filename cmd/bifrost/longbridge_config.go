package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

type quoteCredentials struct {
	AppKey      string `json:"appKey"`
	AppSecret   string `json:"appSecret"`
	AccessToken string `json:"accessToken"`
}

func longbridgeCredentials() (quoteCredentials, error) {
	var config struct {
		Longbridge quoteCredentials `json:"longbridge"`
	}
	path := os.Getenv("BIFROST_CONFIG_FILE")
	explicit := path != ""
	if !explicit {
		path = "/run/bifrost/market-data/config.json"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if explicit || !errors.Is(err, os.ErrNotExist) {
			return quoteCredentials{}, errors.New("cannot read Bifrost configuration file")
		}
	} else if err := json.Unmarshal(data, &config); err != nil {
		return quoteCredentials{}, errors.New("invalid Bifrost JSON configuration")
	}
	c := config.Longbridge
	if c == (quoteCredentials{}) {
		c = quoteCredentials{os.Getenv("LONGBRIDGE_APP_KEY"), os.Getenv("LONGBRIDGE_APP_SECRET"), os.Getenv("LONGBRIDGE_ACCESS_TOKEN")}
	}
	c.AppKey = strings.TrimSpace(c.AppKey)
	c.AppSecret = strings.TrimSpace(c.AppSecret)
	c.AccessToken = strings.TrimSpace(c.AccessToken)
	if c != (quoteCredentials{}) && (c.AppKey == "" || c.AppSecret == "" || c.AccessToken == "") {
		return quoteCredentials{}, errors.New("incomplete Longbridge credentials: configure appKey, appSecret and accessToken together")
	}
	return c, nil
}

func equityExtendedTradesEffectiveAt() (time.Time, error) {
	value := strings.TrimSpace(os.Getenv("BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT"))
	if value == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, value)
	if err != nil || at.IsZero() {
		return time.Time{}, errors.New("BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT must be an RFC3339 timestamp")
	}
	return at.UTC(), nil
}
