package accounts

import (
	"context"
	"errors"
	"strings"

	"bifrost/internal/okxapi"
)

type OKXVerifier struct{ client *okxapi.Client }

func NewOKXVerifier(client *okxapi.Client) *OKXVerifier {
	return &OKXVerifier{client: client}
}

func (c Credentials) OKX() okxapi.Credentials {
	return okxapi.Credentials{APIKey: c.APIKey, SecretKey: c.APISecret, Passphrase: c.Passphrase, Region: c.Region, AccountID: c.accountID}
}

func (v *OKXVerifier) Verify(ctx context.Context, c Credentials) (string, error) {
	if v.client == nil {
		return "", ErrUnavailable
	}
	config, err := okxapi.ReadOnlyAccountConfig(ctx, v.client, c.OKX())
	if err != nil {
		if errors.Is(err, okxapi.ErrReadOnlyRequired) {
			return "", ErrInvalid
		}
		var apiErr *okxapi.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case "50101", "50105", "50110", "50111", "50113", "50119", "50120":
				return "", ErrInvalid
			}
		}
		return "", ErrUnavailable
	}
	// 子账号以自身 UID 独立建账。
	uid := config.UID
	if uid == "" || strings.Trim(uid, "0") == "" {
		return "", ErrInvalid
	}
	for _, digit := range uid {
		if digit < '0' || digit > '9' {
			return "", ErrInvalid
		}
	}
	return uid, nil
}
