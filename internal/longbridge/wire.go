package longbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"bifrost/internal/collection"
	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type quoteFields map[string]json.RawMessage

func (fields *quoteFields) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		*fields = nil
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return fmt.Errorf("%w: expected quote object", collection.ErrEquitySessionUnverified)
	}
	result := make(quoteFields)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		name := key.(string)
		if _, exists := result[name]; exists {
			return fmt.Errorf("%w: duplicate quote field", collection.ErrEquitySessionUnverified)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return err
		}
		result[name] = raw
	}
	*fields = result
	return nil
}

// ProtoJSON accepts either spelling of a field, and rejects duplicate aliases.
func (fields quoteFields) field(protoName, jsonName string) (json.RawMessage, error) {
	protoValue, jsonValue := fields[protoName], fields[jsonName]
	if protoValue != nil && jsonValue != nil {
		return nil, fmt.Errorf("%w: duplicate quote field", collection.ErrEquitySessionUnverified)
	}
	if protoValue != nil {
		return protoValue, nil
	}
	return jsonValue, nil
}

func quoteEnum(raw json.RawMessage, values protoreflect.EnumValueDescriptors) protoreflect.EnumValueDescriptor {
	var name string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &name) == nil {
		return values.ByName(protoreflect.Name(name))
	}
	var number int32
	if json.Unmarshal(raw, &number) == nil {
		return values.ByNumber(protoreflect.EnumNumber(number))
	}
	return nil
}

type wireSession struct {
	value            quotev1.TradeSession
	present, invalid bool
}

func (fields quoteFields) tradeSession() wireSession {
	raw, err := fields.field("trade_session", "tradeSession")
	if err != nil {
		return wireSession{invalid: true}
	}
	if raw == nil || bytes.Equal(raw, []byte("null")) {
		return wireSession{}
	}
	if value := quoteEnum(raw, quotev1.TradeSession(0).Descriptor().Values()); value != nil {
		return wireSession{value: quotev1.TradeSession(value.Number()), present: true}
	}
	return wireSession{present: true, invalid: true}
}

func (s wireSession) matches(expected quotev1.TradeSession, allowMissing bool) bool {
	return !s.invalid && (s.present && s.value == expected || !s.present && allowMissing)
}

type marketRow struct {
	Timestamp, Close, Volume, Price json.Number
	Session                         wireSession
}

func (row *marketRow) UnmarshalJSON(data []byte) error {
	var fields quoteFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	row.Session = fields.tradeSession()
	for key, dest := range map[string]*json.Number{
		"timestamp": &row.Timestamp, "close": &row.Close, "volume": &row.Volume, "price": &row.Price,
	} {
		if raw := fields[key]; raw != nil {
			if err := json.Unmarshal(raw, dest); err != nil {
				return err
			}
		}
	}
	return nil
}

// marketRowTime reads the timestamp alone so rows outside the cutoff do not
// need to satisfy the candidate evidence schema.
func marketRowTime(raw json.RawMessage) (time.Time, bool) {
	var row struct{ Timestamp json.Number }
	if json.Unmarshal(raw, &row) != nil {
		return time.Time{}, false
	}
	seconds, err := row.Timestamp.Int64()
	if err != nil || seconds <= 0 {
		return time.Time{}, false
	}
	return time.Unix(seconds, 0).UTC(), true
}
