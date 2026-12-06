package olostep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// specFile is the live OpenAPI contract of 4 December 2026.
const specFile = "testdata/openapi-2026-12-04.json"

type schema = map[string]any

func loadSpec(t *testing.T) schema {
	t.Helper()
	b, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatal(err)
	}
	var spec schema
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

// specOperation finds the operation for a concrete method and path, such
// as GET /v1/batches/batch_fixture/items for /v1/batches/{batchId}/items.
func specOperation(spec schema, method, path string) (schema, bool) {
	segments := strings.Split(path, "/")
	for template, item := range spec["paths"].(schema) {
		parts := strings.Split(template, "/")
		if len(parts) != len(segments) {
			continue
		}
		match := true
		for i, part := range parts {
			if !strings.HasPrefix(part, "{") && part != segments[i] {
				match = false
				break
			}
		}
		if op, ok := item.(schema)[strings.ToLower(method)].(schema); match && ok {
			return op, true
		}
	}
	return nil, false
}

func successSchema(op schema, status int) (schema, bool) {
	response, ok := op["responses"].(schema)[strconv.Itoa(status)].(schema)
	if !ok {
		return nil, false
	}
	body, ok := response["content"].(schema)["application/json"].(schema)["schema"].(schema)
	return body, ok
}

func requestSchema(op schema) schema {
	body, _ := op["requestBody"].(schema)
	content, _ := body["content"].(schema)
	media, _ := content["application/json"].(schema)
	s, _ := media["schema"].(schema)
	return s
}

func requiredFields(s schema) []string {
	var names []string
	list, _ := s["required"].([]any)
	for _, name := range list {
		names = append(names, name.(string))
	}
	return names
}

// schemaTypes returns the JSON types that a schema or its anyOf
// alternatives allow.
func schemaTypes(s schema) map[string]bool {
	types := map[string]bool{}
	alternatives := []any{s}
	if anyOf, ok := s["anyOf"].([]any); ok {
		alternatives = anyOf
	}
	for _, alternative := range alternatives {
		if kind, ok := alternative.(schema)["type"].(string); ok {
			types[kind] = true
		}
	}
	return types
}

// queryValue decodes the query strings of one parameter by its schema. An
// array parameter gives a list. A scalar parameter must appear once; its
// text becomes a number only when the schema allows a number, so a string
// parameter such as retrieve_id=123 stays a string.
func queryValue(s schema, values []string) (any, error) {
	types := schemaTypes(s)
	scalar := types["string"] || types["integer"] || types["number"] || types["boolean"]
	if types["array"] && (len(values) > 1 || !scalar) {
		itemSchema := s
		for _, alternative := range append([]any{s}, anyOfAlternatives(s)...) {
			if a := alternative.(schema); a["type"] == "array" {
				itemSchema, _ = a["items"].(schema)
			}
		}
		items := make([]any, len(values))
		for i, v := range values {
			items[i] = scalarQueryValue(schemaTypes(itemSchema), v)
		}
		return items, nil
	}
	if len(values) > 1 {
		return nil, fmt.Errorf("scalar parameter repeated %d times", len(values))
	}
	return scalarQueryValue(types, values[0]), nil
}

func anyOfAlternatives(s schema) []any {
	alternatives, _ := s["anyOf"].([]any)
	return alternatives
}

// scalarQueryValue turns one query string into a JSON number when the
// schema allows a number and the text is a number, and into a string otherwise.
func scalarQueryValue(types map[string]bool, text string) any {
	if (types["integer"] || types["number"]) && isNumberLiteral([]byte(text)) {
		return json.Number(text)
	}
	return text
}

// fixtureProblems checks one fixture against the contract: the operation
// and the response status exist, each query parameter is declared and has
// a valid value, required query parameters are present, the request body
// has only declared top-level fields and matches its schema, and the
// response body matches its schema.
func fixtureProblems(spec schema, fc wireCase) []string {
	op, ok := specOperation(spec, fc.Request.Method, fc.Request.Path)
	if !ok {
		return []string{fmt.Sprintf("the spec has no %s %s", fc.Request.Method, fc.Request.Path)}
	}
	problems := queryProblems(op, fc.Request.Query)
	problems = append(problems, requestProblems(requestSchema(op), fc.Request.JSON)...)
	body, ok := successSchema(op, fc.Response.Status)
	if !ok {
		return append(problems, fmt.Sprintf("the spec has no JSON response %d", fc.Response.Status))
	}
	value, err := decodeJSON(fc.Response.JSON)
	if err != nil {
		return append(problems, "response: "+err.Error())
	}
	return append(problems, schemaErrors(body, value, "response")...)
}

func queryProblems(op schema, query [][2]string) []string {
	declared := map[string]schema{}
	required := map[string]bool{}
	parameters, _ := op["parameters"].([]any)
	for _, parameter := range parameters {
		if p := parameter.(schema); p["in"] == "query" {
			declared[p["name"].(string)] = p["schema"].(schema)
			required[p["name"].(string)] = p["required"] == true
		}
	}
	values := map[string][]string{}
	var problems []string
	for _, pair := range query {
		if _, ok := declared[pair[0]]; !ok {
			problems = append(problems, "query parameter "+pair[0]+" is not in the spec")
			continue
		}
		values[pair[0]] = append(values[pair[0]], pair[1])
	}
	for _, name := range sortedKeys(toAny(declared)) {
		if len(values[name]) == 0 {
			if required[name] {
				problems = append(problems, "required query parameter "+name+" is missing")
			}
			continue
		}
		value, err := queryValue(declared[name], values[name])
		if err != nil {
			problems = append(problems, "query."+name+": "+err.Error())
			continue
		}
		problems = append(problems, schemaErrors(declared[name], value, "query."+name)...)
	}
	return problems
}

func toAny(m map[string]schema) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func requestProblems(s schema, body json.RawMessage) []string {
	if len(body) == 0 {
		if s != nil && len(requiredFields(s)) > 0 {
			return []string{"the spec requires a request body"}
		}
		return nil
	}
	value, err := decodeJSON(body)
	if err != nil {
		return []string{"request: " + err.Error()}
	}
	object, ok := value.(map[string]any)
	if s == nil || !ok {
		return []string{"unexpected request body"}
	}
	var problems []string
	properties := s["properties"].(schema)
	for _, name := range sortedKeys(object) {
		if _, ok := properties[name]; !ok {
			problems = append(problems, "request field "+name+" is not in the spec")
		}
	}
	return append(problems, schemaErrors(s, value, "request")...)
}

func TestWireFixturesMatchTheSpec(t *testing.T) {
	spec := loadSpec(t)
	for id, fc := range loadWireCases(t) {
		for _, problem := range fixtureProblems(spec, fc) {
			t.Errorf("%s: %s", id, problem)
		}
	}
}

// TestFixtureCheckerCatchesDrift changes copies of the fixtures in ways
// that break the contract. Each change must give a problem.
func TestFixtureCheckerCatchesDrift(t *testing.T) {
	spec := loadSpec(t)
	cases := loadWireCases(t)
	drifts := map[string]func() wireCase{
		"required query parameter removed": func() wireCase {
			fc := cases["retrieve"]
			fc.Request.Query = [][2]string{{"formats", "html"}}
			return fc
		},
		"query integer not a number": func() wireCase {
			fc := cases["listBatchItems"]
			fc.Request.Query = [][2]string{{"limit", "two"}}
			return fc
		},
		"query enum value unknown": func() wireCase {
			fc := cases["listBatchItems"]
			fc.Request.Query = [][2]string{{"status", "pending"}}
			return fc
		},
		"query scalar repeated": func() wireCase {
			fc := cases["listBatchItems"]
			fc.Request.Query = [][2]string{{"limit", "2"}, {"limit", "invalid"}}
			return fc
		},
		"query scalar repeated with valid values": func() wireCase {
			fc := cases["retrieve"]
			fc.Request.Query = [][2]string{{"retrieve_id", "a"}, {"retrieve_id", "b"}}
			return fc
		},
		"query integer out of range": func() wireCase {
			fc := cases["listBatchItems"]
			fc.Request.Query = [][2]string{{"cursor", "9007199254740992"}}
			return fc
		},
		"response integer out of range": func() wireCase {
			fc := cases["listBatchItems"]
			fc.Response.JSON = replaceJSON(t, fc.Response.JSON, "items_count", "9007199254740992")
			return fc
		},
		"response const changed": func() wireCase {
			fc := cases["getScrape"]
			fc.Response.JSON = replaceJSON(t, fc.Response.JSON, "object", `"batch"`)
			return fc
		},
		"response field not allowed": func() wireCase {
			fc := cases["cancelBatch"]
			fc.Response.JSON = replaceJSON(t, fc.Response.JSON, "extra", "1")
			return fc
		},
		"response count negative": func() wireCase {
			fc := cases["cancelBatch"]
			fc.Response.JSON = replaceJSON(t, fc.Response.JSON, "done_count", "-1")
			return fc
		},
		"request maximum exceeded": func() wireCase {
			fc := cases["createSearch"]
			fc.Request.JSON = replaceJSON(t, fc.Request.JSON, "limit", "26")
			return fc
		},
		"request metadata key too long": func() wireCase {
			fc := cases["updateBatchMetadata"]
			fc.Request.JSON = replaceJSON(t, fc.Request.JSON, "metadata", `{"`+strings.Repeat("k", 41)+`":"v"}`)
			return fc
		},
		"request field unknown": func() wireCase {
			fc := cases["createScrape"]
			fc.Request.JSON = replaceJSON(t, fc.Request.JSON, "max_age", "0")
			return fc
		},
	}
	for name, drift := range drifts {
		if problems := fixtureProblems(spec, drift()); len(problems) == 0 {
			t.Errorf("%s: no problem found", name)
		}
	}
}

// TestFixtureCheckerAcceptsValidQueries: query values are decoded by the
// parameter type, so numeric text in a string parameter stays valid.
func TestFixtureCheckerAcceptsValidQueries(t *testing.T) {
	spec := loadSpec(t)
	cases := loadWireCases(t)
	valid := map[string][][2]string{
		"retrieve":       {{"retrieve_id", "123"}, {"formats", "markdown"}},
		"listBatchItems": {{"status", "failed"}, {"cursor", "-3"}, {"limit", "2e0"}},
		"listCrawlPages": {{"search_query", "42"}, {"formats", "html"}},
	}
	for id, query := range valid {
		fc := cases[id]
		fc.Request.Query = query
		if problems := fixtureProblems(spec, fc); len(problems) != 0 {
			t.Errorf("%s %v: %v", id, query, problems)
		}
	}
}

// replaceJSON returns a copy of an object with one field set to raw JSON.
func replaceJSON(t *testing.T, object json.RawMessage, name, raw string) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(object, &fields); err != nil {
		t.Fatal(err)
	}
	fields[name] = json.RawMessage(raw)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wrongValues are JSON values of another type than the property's type,
// or outside its integer range.
func wrongValues(property schema) []string {
	switch property["type"] {
	case "string":
		return []string{"1", "true", "{}"}
	case "number":
		return []string{`"1"`, "true"}
	case "integer":
		values := []string{`"1"`, "1.5", "9007199254740992"}
		if minimum, ok := property["minimum"].(float64); ok && minimum >= 0 {
			values = append(values, "-1")
		}
		return values
	case "object":
		return []string{"[]", `"x"`}
	case "array":
		return []string{"{}", `"x"`}
	}
	return nil
}

// TestTypedOperationsRequireSpecFields removes each field that the spec
// requires at the top level of a success body, sets it to null, and sets
// it to values of the wrong JSON type. The typed operation must return
// DecodeError. A body with only the required fields must decode, and
// unknown fields must stay in Raw.
func TestTypedOperationsRequireSpecFields(t *testing.T) {
	spec := loadSpec(t)
	for id, fc := range loadWireCases(t) {
		op, _ := specOperation(spec, fc.Request.Method, fc.Request.Path)
		body, _ := successSchema(op, fc.Response.Status)
		required := requiredFields(body)
		properties, _ := body["properties"].(schema)
		var full map[string]json.RawMessage
		if err := json.Unmarshal(fc.Response.JSON, &full); err != nil {
			t.Fatal(err)
		}
		respond := func(t *testing.T, fields map[string]json.RawMessage) (any, error) {
			payload, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			client := injectedClient(t, func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, http.StatusOK, string(payload)), nil
			})
			return operationCases[id].call(t, context.Background(), client, fc)
		}
		with := func(name, raw string) map[string]json.RawMessage {
			fields := map[string]json.RawMessage{}
			for key, value := range full {
				fields[key] = value
			}
			delete(fields, name)
			if raw != "" {
				fields[name] = json.RawMessage(raw)
			}
			return fields
		}
		t.Run(id, func(t *testing.T) {
			minimal := map[string]json.RawMessage{}
			for _, name := range required {
				minimal[name] = full[name]
			}
			if properties["unknown_field"] == nil && body["additionalProperties"] != false {
				minimal["unknown_field"] = json.RawMessage(`{"kept":true}`)
			}
			result, err := respond(t, minimal)
			if err != nil {
				t.Fatalf("a body with only the required fields: %v", err)
			}
			if _, kept := minimal["unknown_field"]; kept && !strings.Contains(rawOf(result), "unknown_field") {
				t.Errorf("unknown field lost from Raw: %s", rawOf(result))
			}
			for _, name := range required {
				values := append([]string{"", "null"}, wrongValues(properties[name].(schema))...)
				for _, raw := range values {
					_, err := respond(t, with(name, raw))
					var decodeErr *DecodeError
					if !errors.As(err, &decodeErr) || !(errors.Is(err, errMissingField) || errors.Is(err, errWrongFieldType)) {
						t.Errorf("%s = %q: expected DecodeError, got %v", name, raw, err)
					}
				}
			}
		})
	}
}

// TestTypedOperationsRequireSpecFieldsOfListElements does the same for the
// required fields of each batch item and each crawl page.
func TestTypedOperationsRequireSpecFieldsOfListElements(t *testing.T) {
	spec := loadSpec(t)
	cases := loadWireCases(t)
	for id, list := range map[string]string{"listBatchItems": "items", "listCrawlPages": "pages"} {
		fc := cases[id]
		op, _ := specOperation(spec, fc.Request.Method, fc.Request.Path)
		body, _ := successSchema(op, fc.Response.Status)
		element := body["properties"].(schema)[list].(schema)["items"].(schema)
		var full map[string]json.RawMessage
		if err := json.Unmarshal(fc.Response.JSON, &full); err != nil {
			t.Fatal(err)
		}
		var elements []map[string]json.RawMessage
		if err := json.Unmarshal(full[list], &elements); err != nil {
			t.Fatal(err)
		}
		for _, name := range requiredFields(element) {
			property := element["properties"].(schema)[name].(schema)
			for _, raw := range append([]string{"", "null"}, wrongValues(property)...) {
				first := map[string]json.RawMessage{}
				for key, value := range elements[0] {
					first[key] = value
				}
				delete(first, name)
				if raw != "" {
					first[name] = json.RawMessage(raw)
				}
				changed, err := json.Marshal([]map[string]json.RawMessage{first})
				if err != nil {
					t.Fatal(err)
				}
				payload := replaceJSON(t, fc.Response.JSON, list, string(changed))
				client := injectedClient(t, func(r *http.Request) (*http.Response, error) {
					return jsonResponse(r, http.StatusOK, string(payload)), nil
				})
				_, err = operationCases[id].call(t, context.Background(), client, fc)
				var decodeErr *DecodeError
				if !errors.As(err, &decodeErr) {
					t.Errorf("%s %s[0].%s = %q: expected DecodeError, got %v", id, list, name, raw, err)
				}
			}
		}
	}
}

// TestBatchErrorObject adds the error object of the contract to each batch
// response. The changed response must match the spec, and Resource.Error
// must hold the object. An absent or null object gives nil. Each field that
// the spec requires in the object, when it is missing, null, or of another
// JSON type, gives DecodeError. So do a value that is not an object and a
// key that differs from a field name only in letter case.
func TestBatchErrorObject(t *testing.T) {
	spec := loadSpec(t)
	cases := loadWireCases(t)
	valid := map[string]json.RawMessage{"type": json.RawMessage(`"storage_write_failed"`), "message": json.RawMessage(`"2 results were not stored"`)}
	validText, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"createBatch", "getBatch", "updateBatchMetadata"} {
		fc := cases[id]
		op, _ := specOperation(spec, fc.Request.Method, fc.Request.Path)
		body, _ := successSchema(op, fc.Response.Status)
		object, ok := body["properties"].(schema)["error"].(schema)
		if !ok {
			t.Fatalf("%s: the spec has no error object", id)
		}
		respond := func(errorObject string) (*APIResponse[Resource], error) {
			payload := fc.Response.JSON
			if errorObject != "" {
				payload = replaceJSON(t, payload, "error", errorObject)
			}
			client := injectedClient(t, func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, http.StatusOK, string(payload)), nil
			})
			result, err := operationCases[id].call(t, context.Background(), client, fc)
			response, _ := result.(*APIResponse[Resource])
			return response, err
		}
		withError := fc
		withError.Response.JSON = replaceJSON(t, fc.Response.JSON, "error", string(validText))
		for _, problem := range fixtureProblems(spec, withError) {
			t.Errorf("%s: %s", id, problem)
		}
		response, err := respond(string(validText))
		if err != nil {
			t.Fatalf("%s with an error object: %v", id, err)
		}
		if got := response.Data.Error; got == nil || *got != (BatchErrorInfo{Type: "storage_write_failed", Message: "2 results were not stored"}) {
			t.Errorf("%s: error object: %+v", id, got)
		}
		for _, absent := range []string{"", "null"} {
			if response, err := respond(absent); err != nil || response.Data.Error != nil {
				t.Errorf("%s with error %q: %v", id, absent, err)
			}
		}
		properties := object["properties"].(schema)
		for _, name := range requiredFields(object) {
			for _, raw := range append([]string{"", "null"}, wrongValues(properties[name].(schema))...) {
				fields := map[string]json.RawMessage{}
				for key, value := range valid {
					fields[key] = value
				}
				delete(fields, name)
				if raw != "" {
					fields[name] = json.RawMessage(raw)
				}
				changed, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				_, err = respond(string(changed))
				var decodeErr *DecodeError
				if !errors.As(err, &decodeErr) || !(errors.Is(err, errMissingField) || errors.Is(err, errWrongFieldType)) {
					t.Errorf("%s error.%s = %q: expected DecodeError, got %v", id, name, raw, err)
				}
			}
		}
		for _, raw := range []string{`"storage_write_failed"`, "[]", "1", `{"type":"storage_write_failed","message":"m","Message":"other"}`} {
			_, err := respond(raw)
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) || !(errors.Is(err, errNotJSONObject) || errors.Is(err, errAmbiguousField)) {
				t.Errorf("%s error = %s: expected DecodeError, got %v", id, raw, err)
			}
		}
	}
}

// TestScrapeResultHasTheSpecFields: ScrapeResult models each property of
// the result object of a scrape response, and no other. Each string field
// is nullable in the spec, so it is a *string.
func TestScrapeResultHasTheSpecFields(t *testing.T) {
	spec := loadSpec(t)
	cases := loadWireCases(t)
	fields := reflect.TypeOf(ScrapeResult{})
	for _, id := range []string{"createScrape", "getScrape"} {
		fc := cases[id]
		op, _ := specOperation(spec, fc.Request.Method, fc.Request.Path)
		body, _ := successSchema(op, fc.Response.Status)
		properties := body["properties"].(schema)["result"].(schema)["properties"].(schema)
		names := jsonNames(fields)
		sort.Strings(names)
		if specNames := sortedKeys(properties); !reflect.DeepEqual(names, specNames) {
			t.Errorf("%s: ScrapeResult has %v, the spec has %v", id, names, specNames)
		}
		for i := 0; i < fields.NumField(); i++ {
			name, _, _ := strings.Cut(fields.Field(i).Tag.Get("json"), ",")
			property, _ := properties[name].(schema)
			types := schemaTypes(property)
			isString := types["string"] && types["null"] && len(types) == 2
			if isString != (fields.Field(i).Type == reflect.TypeOf((*string)(nil))) {
				t.Errorf("%s: %s has Go type %s, the spec allows %v", id, name, fields.Field(i).Type, types)
			}
		}
	}
}

// rawOf returns the Raw body of a typed response.
func rawOf(result any) string {
	switch r := result.(type) {
	case *APIResponse[Resource]:
		return string(r.Raw)
	case *APIResponse[BatchItemsPage]:
		return string(r.Raw)
	case *APIResponse[CrawlPagesPage]:
		return string(r.Raw)
	case *APIResponse[Content]:
		return string(r.Raw)
	case *APIResponse[BatchCancellation]:
		return string(r.Raw)
	}
	return ""
}

func TestErrorFieldIsReadOnlyForBatches(t *testing.T) {
	cases := loadWireCases(t)
	for _, id := range []string{"createScrape", "getCrawl", "createMap", "createAnswer", "createSearch"} {
		fc := cases[id]
		for _, value := range []string{`"failed"`, `{"code":1}`, `[]`} {
			payload := replaceJSON(t, fc.Response.JSON, "error", value)
			client := injectedClient(t, func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, http.StatusOK, string(payload)), nil
			})
			result, err := operationCases[id].call(t, context.Background(), client, fc)
			if err != nil {
				t.Fatalf("%s with error %s: %v", id, value, err)
			}
			response, ok := result.(*APIResponse[Resource])
			if !ok || response.Data.Error != nil {
				t.Errorf("%s with error %s: the error field must stay in Raw only", id, value)
			}
		}
	}
}
