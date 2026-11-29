package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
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
