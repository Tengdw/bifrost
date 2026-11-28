package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"bifrost/internal/precision"
)

const (
	maxExchangeInfoBytes     = 16 << 20
	maxDisplayFractionDigits = 20
)

type displayPrecisionSymbol struct {
	Symbol, BaseAsset, QuoteAsset, Status string
	Filters                               []displayPrecisionFilter
}

type displayPrecisionFilter struct {
	FilterType, StepSize, TickSize string
}

// LoadDisplayPrecision reads and validates a complete symbol catalog for one market.
func LoadDisplayPrecision(ctx context.Context, client *http.Client, market string) (map[string]precision.Rule, error) {
	var endpoint string
	switch market {
	case "spot":
		endpoint = binanceMarket + "/api/v3/exchangeInfo?permissions=SPOT&showPermissionSets=false&symbolStatus=TRADING"
	case "usdm":
		endpoint = "https://fapi.binance.com/fapi/v1/exchangeInfo"
	default:
		return nil, fmt.Errorf("unsupported display precision market %q", market)
	}

	if client == nil {
		client = Client()
	}
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	rules, err := loadExchangeInfo(ctx, &public, endpoint)
	if err != nil {
		return nil, fmt.Errorf("Binance %s exchangeInfo: %w", market, err)
	}
	return rules, nil
}

func loadExchangeInfo(ctx context.Context, client *http.Client, endpoint string) (map[string]precision.Rule, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests, http.StatusTeapot:
		return nil, throttleError(res)
	default:
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}

	// 校验整个响应，防止有效 JSON 前缀掩盖截断或后续的无效数据。
	body, err := io.ReadAll(io.LimitReader(res.Body, maxExchangeInfoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxExchangeInfoBytes {
		return nil, errors.New("response exceeds size limit")
	}
	var response struct {
		Code    int
		Symbols []displayPrecisionSymbol
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if response.Code != 0 {
		return nil, fmt.Errorf("exchange error code %d", response.Code)
	}

	rules := make(map[string]precision.Rule, len(response.Symbols))
	seen := make(map[string]bool, len(response.Symbols))
	for index, symbol := range response.Symbols {
		for _, field := range []string{symbol.Symbol, symbol.BaseAsset, symbol.QuoteAsset, symbol.Status} {
			if field == "" || strings.TrimSpace(field) != field {
				return nil, fmt.Errorf("symbol at index %d has invalid identity or status", index)
			}
		}
		if seen[symbol.Symbol] {
			return nil, fmt.Errorf("duplicate symbol %q", symbol.Symbol)
		}
		seen[symbol.Symbol] = true
		if symbol.Status != "TRADING" {
			continue
		}
		rule, err := symbol.rule()
		if err != nil {
			return nil, fmt.Errorf("symbol %q: %w", symbol.Symbol, err)
		}
		rules[symbol.Symbol] = rule
	}
	if len(rules) == 0 {
		return nil, errors.New("no active symbols")
	}
	return rules, nil
}

func (s displayPrecisionSymbol) rule() (precision.Rule, error) {
	var quantityStep, priceTick string
	for _, filter := range s.Filters {
		var target *string
		var value string
		switch filter.FilterType {
		case "LOT_SIZE":
			target, value = &quantityStep, filter.StepSize
		case "PRICE_FILTER":
			target, value = &priceTick, filter.TickSize
		default:
			continue
		}
		if *target != "" || value == "" {
			return precision.Rule{}, fmt.Errorf("duplicate or incomplete %s filter", filter.FilterType)
		}
		*target = value
	}
	quantity, err := displayStepDigits(quantityStep)
	if err != nil {
		return precision.Rule{}, fmt.Errorf("LOT_SIZE stepSize: %w", err)
	}
	price, err := displayStepDigits(priceTick)
	if err != nil {
		return precision.Rule{}, fmt.Errorf("PRICE_FILTER tickSize: %w", err)
	}
	return precision.Rule{Base: s.BaseAsset, Quote: s.QuoteAsset, QuantityDigits: quantity, PriceDigits: price}, nil
}

func displayStepDigits(raw string) (*int, error) {
	whole, fraction, hasPoint := strings.Cut(raw, ".")
	if whole == "" || (hasPoint && fraction == "") ||
		strings.IndexFunc(whole+fraction, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return nil, errors.New("expected a nonnegative decimal string")
	}
	fraction = strings.TrimRight(fraction, "0")
	if fraction == "" && strings.TrimLeft(whole, "0") == "" {
		return nil, nil
	}
	digits := len(fraction)
	if digits > maxDisplayFractionDigits {
		return nil, fmt.Errorf("fractional precision exceeds %d digits", maxDisplayFractionDigits)
	}
	return &digits, nil
}
