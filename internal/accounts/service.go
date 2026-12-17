package accounts

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrInvalid = errors.New("invalid account request")
var ErrConflict = errors.New("provider account identity conflict")
var ErrDisabled = errors.New("account disabled")
var ErrUnavailable = errors.New("account storage unavailable")

type Credentials struct {
	APIKey     string `json:"apiKey"`
	APISecret  string `json:"apiSecret"`
	Passphrase string `json:"passphrase,omitempty"`
	Region     string `json:"region,omitempty"`
	accountID  string
}
type Account struct {
	PositionScopes []string   `json:"positionScopes"`
	ID             string     `json:"id"`
	Alias          string     `json:"alias"`
	Provider       string     `json:"provider"`
	ProviderName   string     `json:"providerName"`
	Exchange       string     `json:"exchange"`
	Wallets        []string   `json:"wallets"`
	Features       Features   `json:"features"`
	EnabledFrom    time.Time  `json:"enabledFrom"`
	DisabledAt     *time.Time `json:"disabledAt"`
}
type Verifier interface {
	Verify(context.Context, Credentials) (string, error)
}
type Service struct {
	OnBound   func(accountID string)
	pool      *pgxpool.Pool
	aead      cipher.AEAD
	providers map[string]Provider
}

func New(pool *pgxpool.Pool, key []byte, verifier Verifier, extraProviders ...Provider) (*Service, error) {
	return NewWithProviders(pool, key, append([]Provider{BinanceProvider(verifier)}, extraProviders...)...)
}

func NewWithProviders(pool *pgxpool.Pool, key []byte, registrations ...Provider) (*Service, error) {
	if len(key) != 32 {
		return nil, errors.New("master key must contain 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	providers := make(map[string]Provider, len(registrations))
	for _, provider := range registrations {
		if provider.Provider == "" {
			return nil, errors.New("invalid account provider registration")
		}
		if _, exists := providers[provider.Provider]; exists {
			return nil, errors.New("duplicate account provider registration")
		}
		provider.ProviderSupport = provider.ProviderSupport.clone()
		providers[provider.Provider] = provider
	}
	return &Service{pool: pool, aead: aead, providers: providers}, nil
}
func (s *Service) encrypt(id string, c Credentials) ([]byte, []byte, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return s.aead.Seal(nil, nonce, raw, []byte(id)), nonce, nil
}
func (s *Service) decrypt(id string, body, nonce []byte) (Credentials, error) {
	var c Credentials
	if len(nonce) != s.aead.NonceSize() {
		return c, ErrUnavailable
	}
	raw, err := s.aead.Open(nil, nonce, body, []byte(id))
	if err != nil {
		return c, ErrUnavailable
	}
	if err = json.Unmarshal(raw, &c); err != nil {
		return c, ErrUnavailable
	}
	return c, nil
}
func (s *Service) verify(ctx context.Context, provider string, c Credentials) (string, error) {
	p, ok := s.providers[provider]
	if !ok || !p.accepts(c) {
		return "", ErrInvalid
	}
	if p.Verifier == nil {
		return "", ErrUnavailable
	}
	uid, err := p.Verifier.Verify(ctx, c)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(uid) == "" {
		return "", ErrInvalid
	}
	return uid, nil
}
func uuid() string {
	var b [16]byte
	_, err := rand.Read(b[:])
	if err != nil {
		panic("system randomness unavailable")
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func (s *Service) scanAccount(row pgx.Row) (Account, error) {
	var a Account
	if err := row.Scan(&a.ID, &a.Alias, &a.Provider, &a.EnabledFrom, &a.DisabledAt); err != nil {
		return Account{}, err
	}
	a.Exchange = a.Provider
	a.ProviderName = a.Provider
	a.Wallets = []string{}
	if p, ok := s.providers[a.Provider]; ok {
		a.ProviderName = p.DisplayName
		a.Wallets = append(a.Wallets, p.Wallets...)
		a.Features = p.Features
		a.PositionScopes = slices.Clone(p.PositionScopes)
	}
	return a, nil
}

const fields = "id::text,alias,provider,enabled_from,disabled_at"

func (s *Service) Account(ctx context.Context, id string) (Account, error) {
	a, err := s.scanAccount(s.pool.QueryRow(ctx, "SELECT "+fields+" FROM bifrost.accounts WHERE id=$1", id))
	return a, sanitize(err)
}

func (s *Service) List(ctx context.Context) ([]Account, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+fields+" FROM bifrost.accounts ORDER BY enabled_from,id")
	if err != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := s.scanAccount(rows)
		if err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, a)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}
func (s *Service) Bind(ctx context.Context, alias string, c Credentials) (Account, error) {
	return s.BindProvider(ctx, ProviderBinance, alias, c)
}

func (s *Service) BindProvider(ctx context.Context, provider, alias string, c Credentials) (Account, error) {
	var out Account
	if strings.TrimSpace(alias) == "" {
		return out, ErrInvalid
	}
	uid, err := s.verify(ctx, provider, c)
	if err != nil {
		return out, err
	}
	// 采集用应用时钟标记观察，绑定沿用同一时钟以免首批被误判为早于启用。
	enabledFrom := time.Now().UTC()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 组合唯一键让同机构同 UID 的绑定共用行锁与账号主键。
		bound, err := s.scanAccount(tx.QueryRow(ctx, `
			INSERT INTO bifrost.accounts AS a (id,provider,external_account_id,alias,enabled_from,last_verified_at)
			VALUES ($1,$2,$3,$4,$5,now())
			ON CONFLICT (provider,external_account_id) DO UPDATE SET alias=excluded.alias,last_verified_at=now()
			WHERE a.disabled_at IS NULL RETURNING `+fields, uuid(), provider, uid, alias, enabledFrom))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisabled
		}
		if err != nil {
			return ErrUnavailable
		}
		if err = s.saveCredentials(ctx, tx, bound.ID, c); err != nil {
			return err
		}
		out = bound
		return nil
	})
	if err != nil {
		return Account{}, sanitize(err)
	}
	if s.OnBound != nil {
		s.OnBound(out.ID)
	}
	return out, nil
}
func (s *Service) saveCredentials(ctx context.Context, tx pgx.Tx, id string, c Credentials) error {
	body, nonce, err := s.encrypt(id, c)
	if err != nil {
		return ErrUnavailable
	}
	_, err = tx.Exec(ctx, "UPDATE bifrost.account_credentials SET active=false WHERE account_id=$1 AND active", id)
	if err != nil {
		return ErrUnavailable
	}
	_, err = tx.Exec(ctx, "INSERT INTO bifrost.account_credentials(account_id,version,ciphertext,nonce,master_key_version,active) SELECT $1,COALESCE(MAX(version),0)+1,$2,$3,'v1',true FROM bifrost.account_credentials WHERE account_id=$1", id, body, nonce)
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
func sanitize(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrDisabled) || errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return ErrUnavailable
}
func (s *Service) Rotate(ctx context.Context, id string, c Credentials) (Account, error) {
	a, err := s.Account(ctx, id)
	if err != nil {
		return Account{}, err
	}
	if a.DisabledAt != nil {
		return Account{}, ErrDisabled
	}
	id = a.ID
	c.accountID = id
	if c.Region == "" && slices.Contains(s.providers[a.Provider].CredentialFields, "region") {
		previous, err := s.Credentials(ctx, id)
		if err != nil {
			return Account{}, err
		}
		c.Region = previous.Region
	}
	uid, err := s.verify(ctx, a.Provider, c)
	if err != nil {
		return Account{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var provider, existing string
		var disabled *time.Time
		if err := tx.QueryRow(ctx, "SELECT provider,external_account_id,disabled_at FROM bifrost.accounts WHERE id=$1 FOR UPDATE", id).Scan(&provider, &existing, &disabled); err != nil {
			return err
		}
		if provider != a.Provider || existing != uid {
			return ErrConflict
		}
		if disabled != nil {
			return ErrDisabled
		}
		if err := s.saveCredentials(ctx, tx, id, c); err != nil {
			return err
		}
		var err error
		a, err = s.scanAccount(tx.QueryRow(ctx, "UPDATE bifrost.accounts SET last_verified_at=now() WHERE id=$1 RETURNING "+fields, id))
		return err
	})
	if err != nil {
		return Account{}, sanitize(err)
	}
	return a, nil
}
func (s *Service) Update(ctx context.Context, id string, alias *string, enabled *bool) (Account, error) {
	if (alias == nil && enabled == nil) || (enabled != nil && *enabled) || (alias != nil && strings.TrimSpace(*alias) == "") {
		return Account{}, ErrInvalid
	}
	a, err := s.scanAccount(s.pool.QueryRow(ctx, "UPDATE bifrost.accounts SET alias=COALESCE($2,alias),disabled_at=CASE WHEN $3::boolean=false THEN COALESCE(disabled_at,now()) ELSE disabled_at END WHERE id=$1 RETURNING "+fields, id, alias, enabled))
	return a, sanitize(err)
}
func (s *Service) Credentials(ctx context.Context, id string) (Credentials, error) {
	var body, nonce []byte
	var disabled *time.Time
	var accountID string
	err := s.pool.QueryRow(ctx, "SELECT a.id::text,a.disabled_at,c.ciphertext,c.nonce FROM bifrost.accounts a JOIN bifrost.account_credentials c ON c.account_id=a.id AND c.active WHERE a.id=$1", id).Scan(&accountID, &disabled, &body, &nonce)
	if err != nil {
		return Credentials{}, sanitize(err)
	}
	if disabled != nil {
		return Credentials{}, ErrDisabled
	}
	return s.decrypt(accountID, body, nonce)
}
