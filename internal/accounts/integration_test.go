package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"bifrost/db/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testVerifier struct{ uid string }

func (v testVerifier) Verify(_ context.Context, c Credentials) (string, error) {
	if c.APIKey == "different" {
		return "synthetic-other", nil
	}
	return v.uid, nil
}
func integrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("BIFROST_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated postgres required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = migrations.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestBindRotateDisablePersisted(t *testing.T) {
	ctx := context.Background()
	pool := integrationPool(t)
	service, err := New(pool, bytes.Repeat([]byte{1}, 32), testVerifier{uid: "synthetic-" + uuid()})
	if err != nil {
		t.Fatal(err)
	}
	c := Credentials{APIKey: "synthetic", APISecret: "fixture-one"}
	a, err := service.Bind(ctx, "测试账号", c)
	if err != nil {
		t.Fatal(err)
	}
	c.APISecret = "fixture-second"
	same, err := service.Bind(ctx, "改名", c)
	if err != nil || same.ID != a.ID {
		t.Fatal(same, err)
	}
	if _, err = service.Rotate(ctx, a.ID, Credentials{APIKey: "different", APISecret: "fixture-three"}); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted another UID", err)
	}
	got, err := service.Credentials(ctx, a.ID)
	if err != nil || got != c {
		t.Fatal("rotation did not preserve active credential", err)
	}
	enabled := false
	if _, err = service.Update(ctx, a.ID, nil, &enabled); err != nil {
		t.Fatal(err)
	}
	if _, err = service.Credentials(ctx, a.ID); !errors.Is(err, ErrDisabled) {
		t.Fatal("disabled account credentials accepted", err)
	}
	list, err := service.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a2 := range list {
		if a2.ID == a.ID {
			found = a2.DisabledAt != nil
		}
	}
	if !found {
		t.Fatal("disabled history disappeared")
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(c.APISecret)) || bytes.Contains(encoded, []byte("apiKey")) {
		t.Fatal("secret in account response")
	}
	var cipher []byte
	if err = pool.QueryRow(ctx, "SELECT ciphertext FROM bifrost.account_credentials WHERE account_id=$1 AND active", a.ID).Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(cipher, []byte(c.APISecret)) {
		t.Fatal("plaintext persisted")
	}
}

func TestProviderBindingAndRotation(t *testing.T) {
	ctx := context.Background()
	pool := integrationPool(t)
	uid := "synthetic-shared-" + uuid()
	s, err := New(pool, bytes.Repeat([]byte{1}, 32), testVerifier{uid}, OKXProvider(testVerifier{uid}))
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	binance := httptest.NewRecorder()
	handler.ServeHTTP(binance, httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(`{"alias":"Binance","apiKey":"fixture-binance","apiSecret":"fixture-binance-secret"}`)))
	var a Account
	if binance.Code != 201 || json.Unmarshal(binance.Body.Bytes(), &a) != nil || a.Provider != ProviderBinance {
		t.Fatalf("legacy Binance request failed, status %d", binance.Code)
	}
	const concurrentBinds = 8
	responses := make(chan *httptest.ResponseRecorder, concurrentBinds)
	for range concurrentBinds {
		go func() {
			response := httptest.NewRecorder()
			body := `{"alias":"OKX","provider":"okx","apiKey":"fixture-okx","apiSecret":"fixture-okx-secret","passphrase":"fixture-okx-passphrase","region":"us"}`
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/accounts", strings.NewReader(body)))
			responses <- response
		}()
	}
	var okxID string
	for range concurrentBinds {
		response := <-responses
		var b Account
		if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &b) != nil || b.Provider != ProviderOKX || b.Exchange != ProviderOKX || b.ID == a.ID {
			t.Fatalf("expected provider-scoped OKX identity, status %d", response.Code)
		}
		if okxID != "" && b.ID != okxID {
			t.Fatal("concurrent bindings produced different OKX accounts")
		}
		okxID = b.ID
		if strings.Contains(response.Body.String(), "fixture-okx") || strings.Contains(response.Body.String(), `"region"`) {
			t.Fatal("binding response disclosed credentials")
		}
	}
	var total, active int
	if err = pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE active) FROM bifrost.account_credentials WHERE account_id=$1`, okxID).Scan(&total, &active); err != nil || total != concurrentBinds || active != 1 {
		t.Fatal("credential row count or active version differs", total, active, err)
	}
	if got, err := s.Credentials(ctx, okxID); err != nil || got.Region != "us" || got.Passphrase != "fixture-okx-passphrase" {
		t.Fatal("bound OKX credentials unavailable", err)
	}
	path := "/api/v1/accounts/" + strings.ToUpper(okxID) + "/credentials"
	rotated := httptest.NewRecorder()
	handler.ServeHTTP(rotated, httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"apiKey":"fixture-next","apiSecret":"fixture-next-secret","passphrase":"fixture-next-passphrase","region":"eu"}`)))
	var changed Account
	if rotated.Code != 200 || json.Unmarshal(rotated.Body.Bytes(), &changed) != nil || changed.ID != okxID {
		t.Fatalf("rotation changed the account identity, status %d", rotated.Code)
	}
	if got, err := s.Credentials(ctx, okxID); err != nil || got.Region != "eu" || got.Passphrase != "fixture-next-passphrase" {
		t.Fatal("rotation did not persist OKX credentials", err)
	}
	previous, err := s.Credentials(ctx, okxID)
	if err != nil {
		t.Fatal(err)
	}
	previous.Region = ""
	if _, err := s.Rotate(ctx, okxID, previous); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credentials(ctx, okxID); err != nil || got.Region != "eu" {
		t.Fatal("rotation lost the account region", err)
	}
	different := httptest.NewRecorder()
	handler.ServeHTTP(different, httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"apiKey":"different","apiSecret":"fixture-next-secret","passphrase":"fixture-next-passphrase"}`)))
	if different.Code != 409 {
		t.Fatalf("rotation accepted another UID, status %d", different.Code)
	}
	if got, err := s.Account(ctx, okxID); err != nil || got.Provider != ProviderOKX || got.Features.TradeReplay {
		t.Fatal("workspace lookup lost OKX provider capabilities", err)
	}
}
