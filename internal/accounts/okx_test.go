package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"bifrost/internal/okxapi"
)

func TestOKXVerifierUsesCurrentAccountAndRequiresReadOnlyKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		code string
		data string
		want error
	}{
		{"read only", "0", `[{"uid":"12345678901234567890","mainUid":"100","acctLv":"2","posMode":"net_mode","perm":"read_only"}]`, nil},
		{"trade permission", "0", `[{"uid":"1","perm":"read_only,trade"}]`, ErrInvalid},
		{"withdraw permission", "0", `[{"uid":"1","perm":"withdraw,read_only"}]`, ErrInvalid},
		{"unknown permission", "0", `[{"uid":"1","perm":"read_only,future"}]`, ErrInvalid},
		{"missing permission", "0", `[{"uid":"1"}]`, ErrInvalid},
		{"empty account", "0", `[]`, ErrInvalid},
		{"missing current uid", "0", `[{"mainUid":"1","perm":"read_only"}]`, ErrInvalid},
		{"bad passphrase", "50105", `[]`, ErrInvalid},
		{"expired timestamp", "50102", `[]`, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := okxapi.NewClient("", &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "eea.okx.com" || req.URL.Path != okxapi.AccountConfig {
					t.Fatal("wrong OKX identity endpoint")
				}
				body := `{"code":"` + tc.code + `","data":` + tc.data + `}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			c := Credentials{APIKey: "fixture-key", APISecret: "fixture-signing-key", Passphrase: "fixture-passphrase", Region: "eu"}
			uid, err := NewOKXVerifier(client).Verify(context.Background(), c)
			if !errors.Is(err, tc.want) || tc.want == nil && uid != "12345678901234567890" {
				t.Fatal("unexpected OKX verification result", uid, err)
			}
		})
	}
}

func TestProviderMetadataAndOKXCredentialValidation(t *testing.T) {
	s, err := New(nil, bytes.Repeat([]byte{1}, 32), nil, OKXProvider(NewOKXVerifier(nil)))
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/providers", nil))
	var providers []ProviderSupport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &providers) != nil || len(providers) != 2 {
		t.Fatalf("unexpected provider metadata response, status %d", w.Code)
	}
	if binance := providers[0]; binance.Provider != ProviderBinance || !binance.Features.TradeReplay || !slices.Contains(binance.Wallets, "usdm") {
		t.Fatal("Binance metadata differs from collector capabilities")
	}
	if okx := providers[1]; okx.Provider != ProviderOKX || okx.Features.TradeReplay || !slices.Equal(okx.Wallets, []string{"funding", "trading", "earn"}) ||
		!slices.Equal(okx.CredentialFields, []string{"apiKey", "apiSecret", "passphrase", "region"}) {
		t.Fatal("OKX metadata differs from collector capabilities")
	}
	for _, body := range []string{
		`{"alias":"fixture","provider":"okx","apiKey":"fixture-key","apiSecret":"fixture-secret"}`,
		`{"alias":"fixture","provider":"okx","apiKey":"fixture-key","apiSecret":"fixture-secret","passphrase":"fixture-passphrase","region":"https://other.example"}`,
		`{"alias":"fixture","apiKey":"fixture-key","apiSecret":"fixture-secret","region":"us"}`,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(body)))
		if response.Code != 400 {
			t.Fatalf("invalid provider credentials returned status %d", response.Code)
		}
	}
}
