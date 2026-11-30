package okxapi

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

type Requester interface {
	Get(context.Context, Credentials, string, url.Values, any) error
}

type AccountConfiguration struct {
	UID          string `json:"uid"`
	AccountLevel string `json:"acctLv"`
	PositionMode string `json:"posMode"`
	Permission   string `json:"perm"`
}

var ErrReadOnlyRequired = errors.New("OKX API key must have only read_only permission")

// ReadOnlyAccountConfig fetches the current configuration for the signed key.
func ReadOnlyAccountConfig(ctx context.Context, client Requester, credentials Credentials) (AccountConfiguration, error) {
	var configs []AccountConfiguration
	if err := client.Get(ctx, credentials, AccountConfig, nil, &configs); err != nil {
		return AccountConfiguration{}, err
	}
	if len(configs) != 1 || strings.TrimSpace(configs[0].Permission) != "read_only" {
		return AccountConfiguration{}, ErrReadOnlyRequired
	}
	return configs[0], nil
}
