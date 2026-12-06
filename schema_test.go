package olostep

import (
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"testing"
	"unicode/utf8"
)

// schemaErrors lists where value breaks the schema. It covers the keywords
// that the contract uses for the typed operations: type (integers exactly),
// const, enum, required, properties, additionalProperties false,
// propertyNames, items, anyOf (at least one match), oneOf (exactly one),
// minimum, maximum, exclusiveMinimum, exclusiveMaximum, minLength,
// maxLength, minItems, and maxItems. It does not check format or pattern;
// the client tests cover URLs.
func schemaErrors(s schema, value any, at string) []string {
	if alternatives, ok := s["anyOf"].([]any); ok {
		return alternativeErrors(alternatives, value, at, false)
	}
	if alternatives, ok := s["oneOf"].([]any); ok {
		return alternativeErrors(alternatives, value, at, true)
	}
	if kind, ok := s["type"].(string); ok && !hasJSONType(value, kind) {
		return []string{fmt.Sprintf("%s: want %s, got %v", at, kind, value)}
	}
	if constant, ok := s["const"]; ok && fmt.Sprint(constant) != fmt.Sprint(value) {
		return []string{fmt.Sprintf("%s: want %v, got %v", at, constant, value)}
	}
	if enum, ok := s["enum"].([]any); ok && !inEnum(enum, value) {
		return []string{fmt.Sprintf("%s: %v is not in %v", at, value, enum)}
	}
	var errs []string
	switch v := value.(type) {
	case map[string]any:
		errs = objectErrors(s, v, at)
	case []any:
		errs = boundErrors(s, at, "minItems", "maxItems", float64(len(v)))
		if items, ok := s["items"].(schema); ok {
			for i, child := range v {
				errs = append(errs, schemaErrors(items, child, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	case string:
		errs = boundErrors(s, at, "minLength", "maxLength", float64(utf8.RuneCountInString(v)))
	case json.Number:
		errs = numberErrors(s, v, at)
	}
	return errs
}

func alternativeErrors(alternatives []any, value any, at string, exactlyOne bool) []string {
	var first []string
	matches := 0
	for i, alternative := range alternatives {
		errs := schemaErrors(alternative.(schema), value, at)
		if len(errs) == 0 {
			matches++
		}
		if i == 0 {
			first = errs
		}
	}
	switch {
	case matches == 0:
		return first
	case exactlyOne && matches > 1:
		return []string{fmt.Sprintf("%s: matches %d alternatives of oneOf", at, matches)}
	}
	return nil
}

func objectErrors(s schema, v map[string]any, at string) []string {
	var errs []string
	for _, name := range requiredFields(s) {
		if _, ok := v[name]; !ok {
			errs = append(errs, at+"."+name+": missing")
		}
	}
	properties, _ := s["properties"].(schema)
	names, _ := s["propertyNames"].(schema)
	for _, name := range sortedKeys(v) {
		if names != nil {
			errs = append(errs, schemaErrors(names, name, at+" key "+name)...)
		}
		if property, ok := properties[name].(schema); ok {
			errs = append(errs, schemaErrors(property, v[name], at+"."+name)...)
		} else if extra, ok := s["additionalProperties"]; ok {
			if extra == false {
				errs = append(errs, at+"."+name+": not allowed")
			} else if extraSchema, ok := extra.(schema); ok {
				errs = append(errs, schemaErrors(extraSchema, v[name], at+"."+name)...)
			}
		}
	}
	return errs
}

// boundErrors checks a length or a count against a pair of keywords.
func boundErrors(s schema, at, minimum, maximum string, size float64) []string {
	if low, ok := s[minimum].(float64); ok && size < low {
		return []string{fmt.Sprintf("%s: %s %v, got %v", at, minimum, low, size)}
	}
	if high, ok := s[maximum].(float64); ok && size > high {
		return []string{fmt.Sprintf("%s: %s %v, got %v", at, maximum, high, size)}
	}
	return nil
}

func numberErrors(s schema, n json.Number, at string) []string {
	value, ok := new(big.Rat).SetString(n.String())
	if !ok {
		return []string{at + ": not a number"}
	}
	checks := []struct {
		keyword string
		fails   func(int) bool
	}{
		{"minimum", func(c int) bool { return c < 0 }},
		{"maximum", func(c int) bool { return c > 0 }},
		{"exclusiveMinimum", func(c int) bool { return c <= 0 }},
		{"exclusiveMaximum", func(c int) bool { return c >= 0 }},
	}
	var errs []string
	for _, check := range checks {
		if bound, ok := s[check.keyword].(float64); ok && check.fails(value.Cmp(new(big.Rat).SetFloat64(bound))) {
			errs = append(errs, fmt.Sprintf("%s: %s %v, got %s", at, check.keyword, bound, n))
		}
	}
	return errs
}

func hasJSONType(value any, kind string) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "integer":
		n, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, whole := ExactInt64(n)
		return whole
	}
	return true
}

func inEnum(enum []any, value any) bool {
	for _, allowed := range enum {
		if fmt.Sprint(allowed) == fmt.Sprint(value) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestSchemaCheckerFindsProblems(t *testing.T) {
	s := schema{"type": "object", "required": []any{"id", "count"}, "additionalProperties": false, "properties": schema{
		"id":    schema{"type": "string", "minLength": 1.0},
		"count": schema{"type": "integer", "minimum": 0.0, "maximum": 9007199254740991.0},
		"kind":  schema{"anyOf": []any{schema{"type": "string", "const": "batch"}, schema{"type": "null"}}},
		"one":   schema{"oneOf": []any{schema{"type": "number"}, schema{"type": "integer"}}},
		"tags":  schema{"type": "array", "minItems": 1.0, "items": schema{"type": "string"}},
	}}
	for body, want := range map[string]int{
		`{"id":"a","count":2.0}`:              0,
		`{"id":"a","count":2,"kind":null}`:    0,
		`{"id":"a","count":1,"one":1.5}`:      0,
		`{"count":2}`:                         1,
		`{"id":1,"count":2.5}`:                2,
		`{"id":"a","count":1,"kind":"crawl"}`: 1,
		`{"id":"","count":1}`:                 1,
		`{"id":"a","count":-1}`:               1,
		`{"id":"a","count":9007199254740992}`: 1,
		`{"id":"a","count":1,"one":1}`:        1,
		`{"id":"a","count":1,"tags":[]}`:      1,
		`{"id":"a","count":1,"extra":true}`:   1,
	} {
		value, err := decodeJSON([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if got := schemaErrors(s, value, "body"); len(got) != want {
			t.Errorf("%s: got %v, want %d problems", body, got, want)
		}
	}
}
