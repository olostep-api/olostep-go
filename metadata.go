package olostep

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

const maxMetadataPairs = 50

// MetadataUpdate models the metadata union on create and metadata-update
// endpoints: a JSON object of scalar values (plus nil on updates to delete a
// key), an empty string "", or JSON null to clear metadata.
type MetadataUpdate struct {
	clearNull        bool
	clearEmptyString bool
	values           map[string]any
}

// Metadata builds a MetadataUpdate from key-value pairs. Values may be strings,
// finite numbers, booleans, or (on update requests) nil to delete a key.
func Metadata(values map[string]any) *MetadataUpdate {
	copied := make(map[string]any, len(values))
	for k, v := range values {
		copied[k] = v
	}
	return &MetadataUpdate{values: copied}
}

// ClearMetadata clears metadata by sending JSON null.
func ClearMetadata() *MetadataUpdate {
	return &MetadataUpdate{clearNull: true}
}

// ClearMetadataEmpty clears metadata by sending an empty JSON string "".
func ClearMetadataEmpty() *MetadataUpdate {
	return &MetadataUpdate{clearEmptyString: true}
}

// MarshalJSON encodes the metadata union as null, "", or a JSON object.
func (m MetadataUpdate) MarshalJSON() ([]byte, error) {
	if m.clearNull {
		return []byte("null"), nil
	}
	if m.clearEmptyString {
		return []byte(`""`), nil
	}
	if m.values == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m.values)
}

// UnmarshalJSON decodes null, "", or a JSON object into MetadataUpdate so
// request structs survive a JSON round trip.
func (m *MetadataUpdate) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*m = MetadataUpdate{clearNull: true}
		return nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		if text != "" {
			return errors.New("string metadata must be empty")
		}
		*m = MetadataUpdate{clearEmptyString: true}
		return nil
	}
	var values map[string]any
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return err
	}
	*m = MetadataUpdate{values: values}
	return nil
}

func (m *MetadataUpdate) validate(allowNullValues bool) error {
	if m == nil || m.clearNull || m.clearEmptyString {
		return nil
	}
	if len(m.values) > maxMetadataPairs {
		return invalid(fmt.Sprintf("metadata can have at most %d keys", maxMetadataPairs))
	}
	for key, value := range m.values {
		if utf8.RuneCountInString(key) > maxMetadataKeyLength {
			return invalid(fmt.Sprintf("metadata keys can have at most %d characters", maxMetadataKeyLength))
		}
		if strings.ContainsAny(key, "[]") {
			return invalid("metadata keys must not contain '[' or ']'")
		}
		if err := checkMetadataValue(value, allowNullValues); err != nil {
			return err
		}
	}
	return nil
}

func checkMetadataValue(value any, allowNull bool) error {
	switch v := value.(type) {
	case nil:
		if !allowNull {
			return invalid("metadata values on create must be strings, finite numbers, or booleans")
		}
		return nil
	case string:
		if utf8.RuneCountInString(v) > maxMetadataValueLength {
			return invalid(fmt.Sprintf("metadata values can have at most %d characters", maxMetadataValueLength))
		}
		return nil
	case bool:
		return nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return nil
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return invalid("metadata number values must be finite")
		}
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return invalid("metadata number values must be finite")
		}
		return nil
	default:
		return invalid("metadata values must be strings, finite numbers, booleans, or null on update")
	}
}
