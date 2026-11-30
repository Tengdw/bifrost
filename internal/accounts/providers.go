package accounts

import (
	"slices"
	"strings"

	"bifrost/internal/holdings"
	"bifrost/internal/okxapi"
)

const (
	ProviderBinance = "binance"
	ProviderOKX     = "okx"
)

type Features struct {
	TradeReplay bool `json:"tradeReplay"`
}

type ProviderSupport struct {
	PositionScopes   []string `json:"positionScopes"`
	Provider         string   `json:"provider"`
	DisplayName      string   `json:"displayName"`
	Wallets          []string `json:"wallets"`
	CredentialFields []string `json:"credentialFields"`
	Features         Features `json:"features"`
}

type Provider struct {
	ProviderSupport
	Verifier Verifier
}

func BinanceProvider(verifier Verifier) Provider {
	return Provider{ProviderSupport: ProviderSupport{
		Provider:         ProviderBinance,
		DisplayName:      "币安",
		PositionScopes:   []string{"usdm"},
		Wallets:          slices.Clone(holdings.WalletNames),
		CredentialFields: []string{"apiKey", "apiSecret"},
		Features:         Features{TradeReplay: true},
	}, Verifier: verifier}
}

func OKXProvider(verifier Verifier) Provider {
	return Provider{ProviderSupport: ProviderSupport{
		Provider:         ProviderOKX,
		DisplayName:      "OKX",
		PositionScopes:   []string{"trading"},
		Wallets:          []string{"funding", "trading", "earn"},
		CredentialFields: []string{"apiKey", "apiSecret", "passphrase", "region"},
	}, Verifier: verifier}
}

func (p ProviderSupport) clone() ProviderSupport {
	p.PositionScopes = slices.Clone(p.PositionScopes)
	p.Wallets = slices.Clone(p.Wallets)
	p.CredentialFields = slices.Clone(p.CredentialFields)
	return p
}

func (p ProviderSupport) accepts(c Credentials) bool {
	if strings.TrimSpace(c.APIKey) == "" || strings.TrimSpace(c.APISecret) == "" {
		return false
	}
	requiresPassphrase := slices.Contains(p.CredentialFields, "passphrase")
	if requiresPassphrase && strings.TrimSpace(c.Passphrase) == "" || !requiresPassphrase && c.Passphrase != "" {
		return false
	}
	if c.Region == "" {
		return true
	}
	return slices.Contains(p.CredentialFields, "region") &&
		(c.Region == okxapi.RegionGlobal || c.Region == okxapi.RegionUS || c.Region == okxapi.RegionEU)
}

func (s *Service) Providers() []ProviderSupport {
	result := make([]ProviderSupport, 0, len(s.providers))
	for _, p := range s.providers {
		result = append(result, p.ProviderSupport.clone())
	}
	slices.SortFunc(result, func(a, b ProviderSupport) int { return strings.Compare(a.Provider, b.Provider) })
	return result
}
