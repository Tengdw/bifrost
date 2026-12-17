package okx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/holdingrequest"
	"bifrost/internal/okxapi"
	"bifrost/internal/precision"
)

const (
	publicOrigin       = okxapi.DefaultBaseURL
	instrumentsPath    = "/api/v5/public/instruments"
	underlyingsPath    = "/api/v5/public/underlying"
	maxPrecisionBytes  = 16 << 20
	maxPrecisionDigits = 20
)

type instrument struct {
	InstID, InstType, InstFamily, Uly   string
	State, BaseCcy, QuoteCcy, SettleCcy string
	TickSz, LotSz                       string
}

// LoadDisplayPrecision reads a complete public instrument catalog for one market.
func LoadDisplayPrecision(ctx context.Context, client *http.Client, market string) (map[string]precision.Rule, error) {
	switch market {
	case "spot", "margin", "swap", "futures", "option":
	default:
		return nil, fmt.Errorf("unsupported OKX precision market %q", market)
	}
	if client == nil {
		client = http.DefaultClient
	}
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	rules, err := loadInstrumentRules(ctx, &public, strings.ToUpper(market))
	if err != nil {
		return nil, fmt.Errorf("OKX %s instrument catalog: %w", market, err)
	}
	return rules, nil
}

func loadInstrumentRules(ctx context.Context, client *http.Client, instType string) (map[string]precision.Rule, error) {
	query := url.Values{"instType": {instType}}
	underlyings := []string{""}
	if instType == "OPTION" {
		var data [][]string
		if err := readPublicData(ctx, client, underlyingsPath, query, &data); err != nil {
			return nil, fmt.Errorf("read option underlyings: %w", err)
		}
		if len(data) != 1 || len(data[0]) == 0 {
			return nil, errors.New("no option underlyings")
		}
		underlyings = data[0]
	}
	rules := make(map[string]precision.Rule)
	seenInstruments := make(map[string]bool)
	seenUnderlyings := make(map[string]bool)
	for _, underlying := range underlyings {
		if instType == "OPTION" {
			if _, _, ok := splitPair(underlying); !ok || seenUnderlyings[underlying] {
				return nil, errors.New("invalid or duplicate option underlying")
			}
			seenUnderlyings[underlying] = true
			// 同一个指数可能同时包含币本位和美元保证金的合约组。
			query.Set("uly", underlying)
		}
		var catalog []instrument
		if err := readPublicData(ctx, client, instrumentsPath, query, &catalog); err != nil {
			return nil, err
		}
		if catalog == nil {
			return nil, errors.New("missing instrument list")
		}
		for _, item := range catalog {
			if !validIdentity(item.InstID) || item.InstType != instType ||
				(underlying != "" && item.Uly != underlying) || seenInstruments[item.InstID] {
				return nil, errors.New("invalid or duplicate instrument identity")
			}
			seenInstruments[item.InstID] = true
			switch item.State {
			case "live", "suspend", "rebase", "post_only", "preopen":
			case "test", "expired":
				continue
			default:
				return nil, fmt.Errorf("instrument %q has unknown state", item.InstID)
			}
			rule, err := item.rule()
			if err != nil {
				return nil, fmt.Errorf("instrument %q: %w", item.InstID, err)
			}
			rules[item.InstID] = rule
		}
	}
	if len(rules) == 0 {
		return nil, errors.New("no listed instrument rules")
	}
	return rules, nil
}

func (item instrument) family() string {
	if item.InstFamily != "" {
		return item.InstFamily
	}
	return item.Uly
}

func (item instrument) rule() (precision.Rule, error) {
	base, quote := item.BaseCcy, item.QuoteCcy
	if item.InstType != "SPOT" && item.InstType != "MARGIN" {
		var ok bool
		base, quote, ok = splitPair(item.family())
		if !ok {
			return precision.Rule{}, errors.New("invalid derivative instrument family")
		}
		if item.InstType == "OPTION" && validIdentity(item.SettleCcy) {
			quote = item.SettleCcy
		}
	}
	if !validIdentity(base) || !validIdentity(quote) {
		return precision.Rule{}, errors.New("missing base or quote currency")
	}
	quantityDigits, err := stepDigits(item.LotSz)
	if err != nil {
		return precision.Rule{}, fmt.Errorf("lotSz: %w", err)
	}
	priceDigits, err := stepDigits(item.TickSz)
	if err != nil {
		return precision.Rule{}, fmt.Errorf("tickSz: %w", err)
	}
	return precision.Rule{Base: base, Quote: quote, QuantityDigits: &quantityDigits, PriceDigits: &priceDigits}, nil
}

func splitPair(raw string) (base, quote string, valid bool) {
	base, quote, found := strings.Cut(raw, "-")
	return base, quote, found && validIdentity(base) && validIdentity(quote) && !strings.Contains(quote, "-")
}

func stepDigits(raw string) (int, error) {
	whole, fraction, point := strings.Cut(raw, ".")
	if whole == "" || (point && fraction == "") ||
		strings.IndexFunc(whole+fraction, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, errors.New("expected positive decimal step")
	}
	fraction = strings.TrimRight(fraction, "0")
	if (strings.TrimLeft(whole, "0") == "" && fraction == "") || len(fraction) > maxPrecisionDigits {
		return 0, errors.New("invalid decimal step")
	}
	return len(fraction), nil
}

type publicThrottle time.Duration

func (e publicThrottle) Error() string             { return "OKX public API rate limit" }
func (e publicThrottle) RetryDelay() time.Duration { return time.Duration(e) }

func readPublicData(ctx context.Context, client *http.Client, path string, query url.Values, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, publicOrigin+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cache-Control", "no-cache")
	managed := holdingrequest.Active(ctx)
	res, err := holdingrequest.HTTPClient(ctx, client).Do(req)
	if err != nil {
		if managed {
			return holdingrequest.TransportFailure(err)
		}
		return err
	}
	defer res.Body.Close()
	if managed && res.StatusCode != http.StatusOK {
		return holdingrequest.HTTPFailure(res.StatusCode, res.Header.Get("Retry-After"), time.Now())
	}
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		return publicThrottle(publicRetryDelay(res.Header.Get("Retry-After")))
	default:
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPrecisionBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxPrecisionBytes {
		return errors.New("public response exceeds size limit")
	}
	var envelope struct {
		Code string
		Data json.RawMessage
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	switch envelope.Code {
	case "0":
	case "50011", "50040":
		if managed {
			return holdingrequest.HTTPFailure(http.StatusTooManyRequests, res.Header.Get("Retry-After"), time.Now())
		}
		return publicThrottle(publicRetryDelay(res.Header.Get("Retry-After")))
	default:
		if path == historyCandlesPath && envelope.Code == "51001" {
			return nil // The requested historical instrument is unavailable.
		}
		// 只反馈数字错误码，交易所自由文本不进入服务日志。
		code, err := strconv.Atoi(envelope.Code)
		if err != nil {
			return errors.New("missing numeric OKX response code")
		}
		return fmt.Errorf("OKX response code %d", code)
	}
	if err := json.Unmarshal(envelope.Data, dst); err != nil {
		return fmt.Errorf("decode public data: %w", err)
	}
	return nil
}

func publicRetryDelay(raw string) time.Duration {
	if seconds, err := strconv.ParseInt(raw, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(raw); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}
