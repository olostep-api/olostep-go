package olostep

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// fieldKind is the JSON type that the API contract declares for a required
// response field.
type fieldKind int

const (
	kindString fieldKind = iota
	kindNumber
	// kindInteger is a whole number from -(2^53-1) to 2^53-1, in any JSON form.
	kindInteger
	// kindCount is a whole number from 0 to 2^53-1, in any JSON form.
	kindCount
	kindObject
	kindArray
)

// field is a required response field and its declared JSON type.
type field struct {
	name string
	kind fieldKind
}

// fieldError adds a field name from the SDK to a decoding error.
type fieldError struct {
	name  string
	cause error
}

func (e *fieldError) Error() string { return e.cause.Error() }

func (e *fieldError) Unwrap() error { return e.cause }

// inField adds the name of an enclosing field to the error of a nested
// value: "items.url" for an item without a url, or "items" for an item
// that is not a JSON object. Any other error keeps its own path.
func inField(name string, err error) error {
	var inner *fieldError
	switch {
	case errors.As(err, &inner):
		return &fieldError{name + "." + inner.name, err}
	case errors.Is(err, errNotJSONObject):
		return &fieldError{name, err}
	}
	return err
}

// modelError names the field of a JSON type error inside the model T, so
// that an enclosing decoder can add its own path with inField. Without it,
// encoding/json can report a field of the enclosing value, or only the
// enclosing field. An error of another kind is returned as it is.
func modelError[T any](err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if name := jsonFieldPath(reflect.TypeFor[T](), typeErr.Field); name != "" {
			return &fieldError{name, err}
		}
	}
	return err
}

// newDecodeError keeps the decoding error and finds its field name, if known.
func newDecodeError[T any](x exchange, cause error) *DecodeError {
	var name string
	var fieldErr *fieldError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(cause, &fieldErr):
		name = fieldErr.name
		if cause == fieldErr {
			cause = fieldErr.cause
		}
	case errors.As(cause, &typeErr):
		name = jsonFieldPath(reflect.TypeFor[T](), typeErr.Field)
	}
	return &DecodeError{
		StatusCode: x.status,
		Headers:    x.headers,
		Field:      name,
		details:    &errorDetails{body: x.body, cause: cause},
	}
}

// matches reports whether raw, a JSON value that is not null, has this kind.
func (k fieldKind) matches(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	switch k {
	case kindString:
		return raw[0] == '"'
	case kindObject:
		return raw[0] == '{'
	case kindArray:
		return raw[0] == '['
	case kindNumber:
		return isNumberLiteral(raw)
	case kindInteger, kindCount:
		value, whole := ExactInt64(json.Number(raw))
		return isNumberLiteral(raw) && whole && inSafeRange(value) && (k == kindInteger || value >= 0)
	}
	return false
}

// decode reads a successful response. A typed operation needs a JSON
// object with every field in required, of the declared JSON type,
// whatever the status code. RawRequest accepts an empty body or one JSON
// value.
func decode[T any](required []field, x exchange) (*APIResponse[T], error) {
	result := &APIResponse[T]{Raw: bytes.Clone(x.body), StatusCode: x.status, Headers: x.headers}
	if !expectsObject[T]() && len(x.body) == 0 {
		return result, nil
	}
	if expectsObject[T]() {
		if err := checkObject(x.body, required, jsonNames(reflect.TypeFor[T]())); err != nil {
			return nil, newDecodeError[T](x, err)
		}
	}
	if err := json.Unmarshal(x.body, &result.Data); err != nil {
		return nil, newDecodeError[T](x, err)
	}
	return result, nil
}

// expectsObject reports whether T is a typed model rather than raw JSON.
func expectsObject[T any]() bool {
	var zero T
	_, raw := any(zero).(json.RawMessage)
	return !raw
}

// jsonNames returns the JSON names of the fields of a struct type.
func jsonNames(t reflect.Type) []string {
	if t.Kind() != reflect.Struct {
		return nil
	}
	var names []string
	for i := 0; i < t.NumField(); i++ {
		if name := jsonFieldName(t.Field(i)); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// jsonFieldName returns the JSON name declared in a struct field's tag.
func jsonFieldName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

// jsonFieldPath resolves a decoder path to SDK tags. Some Go versions include
// the server's key spelling and array indices in UnmarshalTypeError.Field.
func jsonFieldPath(t reflect.Type, path string) string {
	var names []string
parts:
	for _, part := range strings.Split(path, ".") {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			kind := t.Kind()
			t = t.Elem()
			if kind != reflect.Pointer {
				if _, err := strconv.ParseUint(part, 10, 64); err == nil {
					continue parts
				}
			}
		}
		if t.Kind() != reflect.Struct || part == "" {
			return ""
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if name := jsonFieldName(f); f.IsExported() && strings.EqualFold(name, part) {
				names = append(names, name)
				t = f.Type
				continue parts
			}
		}
		return ""
	}
	return strings.Join(names, ".")
}

// checkObject requires a JSON object in which each required field is
// present, not null, and of its declared JSON type. encoding/json also
// matches keys without regard to letter case, so the object must not have
// a key that differs from a modeled name only in case, such as "ID" next
// to "id". Otherwise the typed value could come from another key than the
// checked one.
func checkObject(body []byte, required []field, modeled []string) error {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errNotJSONObject
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return err
	}
	for key := range fields {
		for _, name := range modeled {
			if key != name && strings.EqualFold(key, name) {
				return &fieldError{name, fmt.Errorf("%w: %s", errAmbiguousField, name)}
			}
		}
	}
	for _, f := range required {
		value, ok := fields[f.name]
		if !ok || string(value) == "null" {
			return &fieldError{f.name, fmt.Errorf("%w: %s", errMissingField, f.name)}
		}
		if !f.kind.matches(value) {
			return &fieldError{f.name, fmt.Errorf("%w: %s", errWrongFieldType, f.name)}
		}
	}
	return nil
}
