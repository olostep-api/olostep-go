package olostep

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sentinel is a fake secret. No fmt output of an SDK value may contain it.
const sentinel = "sentinel-secret-7f3a"

// valueError is a value-typed error, which fmt prints field by field.
type valueError struct{ Text string }

func (e valueError) Error() string { return e.Text }

// verbs are the fmt verbs that a log line can use.
var verbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"}

// leaks returns the forms of the sentinel that an output must not contain.
func leaks() []string {
	return []string{sentinel, hex.EncodeToString([]byte(sentinel)), strings.ToUpper(hex.EncodeToString([]byte(sentinel))), "Set-Cookie"}
}

// forms returns a value as a pointer, as a value, wrapped, and nested.
func forms(value any) []any {
	out := []any{value, []any{value}, struct{ Field any }{value}, map[string]any{"field": value}}
	if v := reflect.ValueOf(value); v.Kind() == reflect.Pointer {
		out = append(out, v.Elem().Interface())
	}
	if err, ok := value.(error); ok {
		out = append(out, fmt.Errorf("wrapped: %w", err))
	}
	return out
}

func TestFormattingNeverShowsSecrets(t *testing.T) {
	headers := http.Header{"Set-Cookie": {"session=" + sentinel}}
	body := json.RawMessage(`{"detail":"` + sentinel + `"}`)
	cause := valueError{Text: sentinel}
	client, err := NewClient(Config{APIKey: sentinel})
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{
		"APIError":                &APIError{StatusCode: 500, Headers: headers, details: &errorDetails{body: body}},
		"DecodeError":             &DecodeError{StatusCode: 200, Headers: headers, Field: "total_urls", details: &errorDetails{body: body, cause: cause}},
		"TransportError":          transportError(cause),
		"ValidationError":         &ValidationError{Reason: "limit must be from 1 to 25", details: &errorDetails{cause: cause}},
		"ResponseLimitError":      &ResponseLimitError{StatusCode: 200, Limit: 8},
		"WaitTimeoutError":        &WaitTimeoutError{JobID: sentinel},
		"UnexpectedJobStateError": &UnexpectedJobStateError{JobID: sentinel, Status: sentinel, response: &APIResponse[Resource]{Data: Resource{ID: sentinel, Result: body}, Raw: body, StatusCode: 200, Headers: headers}},
		"PaginationError":         &PaginationError{Reason: PaginationInvalidCursor},
		"APIResponse":             &APIResponse[Resource]{Data: Resource{ID: sentinel, Result: body}, Raw: body, StatusCode: 200, Headers: headers},
		"raw APIResponse":         &APIResponse[json.RawMessage]{Data: body, Raw: body, StatusCode: 200, Headers: headers},
		"Config":                  &Config{APIKey: sentinel, BaseURL: "https://user:" + sentinel + "@example.com"},
		"Config with path":        &Config{BaseURL: "ftp://" + sentinel + ".example/path"},
		"Client":                  client,
	}
	for name, value := range values {
		for _, form := range forms(value) {
			for _, verb := range verbs {
				text := fmt.Sprintf(verb, form)
				for _, leak := range leaks() {
					if strings.Contains(text, leak) {
						t.Errorf("%s: %s of %T shows %q: %s", name, verb, form, leak, text)
					}
				}
			}
		}
	}
	if string(values["APIError"].(*APIError).RawBody()) != string(body) || !errors.Is(transportError(context.DeadlineExceeded), context.DeadlineExceeded) {
		t.Error("deliberate access through RawBody or Unwrap was lost")
	}
}

// TestErrorFormatsAreExact checks the output of each verb for each error type.
func TestErrorFormatsAreExact(t *testing.T) {
	for _, tc := range []struct {
		err     error
		message string
		goForm  string
	}{
		{&APIError{StatusCode: 500}, "olostep: API returned HTTP 500", "&olostep.APIError{StatusCode:500}"},
		{&DecodeError{StatusCode: 200}, "olostep: response could not be decoded", `&olostep.DecodeError{StatusCode:200, Field:""}`},
		{&DecodeError{StatusCode: 200, Field: "total_urls"}, `olostep: response could not be decoded: field "total_urls"`, `&olostep.DecodeError{StatusCode:200, Field:"total_urls"}`},
		{&TransportError{}, "olostep: HTTP transport failed", "&olostep.TransportError{}"},
		{&ValidationError{Reason: "x"}, "olostep: invalid configuration or request: x", `&olostep.ValidationError{Reason:"x"}`},
		{&ResponseLimitError{StatusCode: 200, Limit: 8}, "olostep: response exceeds the configured byte limit", "&olostep.ResponseLimitError{StatusCode:200, Limit:8}"},
		{&WaitTimeoutError{}, "olostep: local wait budget exhausted; remote job may still run", "&olostep.WaitTimeoutError{}"},
		{&UnexpectedJobStateError{}, "olostep: unexpected job state; stopped waiting", "&olostep.UnexpectedJobStateError{}"},
		{&PaginationError{Reason: PaginationRepeatedCursor}, "olostep: pagination stopped: repeated cursor", `&olostep.PaginationError{Reason:"repeated cursor"}`},
	} {
		value := reflect.ValueOf(tc.err).Elem().Interface()
		for _, form := range []any{tc.err, value} {
			for _, verb := range verbs {
				want := tc.message
				switch verb {
				case "%#v":
					want = tc.goForm
				case "%q":
					want = fmt.Sprintf("%q", tc.message)
				}
				if got := fmt.Sprintf(verb, form); got != want {
					t.Errorf("%s of %T: got %q, want %q", verb, form, got, want)
				}
			}
		}
	}
}

func TestConfigAndResponseFormats(t *testing.T) {
	for config, want := range map[*Config]string{
		{APIKey: "k", BaseURL: "https://api.olostep.com/", Timeout: 1}: "olostep.Config{APIKey:[REDACTED] BaseURL:https://api.olostep.com Timeout:1ns MaxResponseBytes:0}",
		{BaseURL: "https://user:pass@example.com"}:                     "olostep.Config{APIKey: BaseURL:[INVALID] Timeout:0s MaxResponseBytes:0}",
		{}: "olostep.Config{APIKey: BaseURL: Timeout:0s MaxResponseBytes:0}",
	} {
		expectEqual(t, "config", fmt.Sprintf("%+v", config), want)
	}
	response := APIResponse[Resource]{Raw: []byte("{}"), StatusCode: 200}
	expectEqual(t, "response", fmt.Sprintf("%#v", response), "olostep.APIResponse{StatusCode:200 Raw:2 bytes}")
}

// misusedFormats have a verb that fmt reports as wrong for an error, such
// as %w outside fmt.Errorf. fmt then skips Format and prints the fields of
// the value. go vet reports such calls, so the formats are variables here.
var misusedFormats = []string{"request failed: %w", "%z", "%p"}

// TestMisusedVerbsDoNotShowPrivateData: when fmt skips Format, the private
// body and the underlying error stay behind a pointer and print as an
// address only. Public fields, such as Headers, are not covered.
func TestMisusedVerbsDoNotShowPrivateData(t *testing.T) {
	body := json.RawMessage(`{"detail":"` + sentinel + `"}`)
	cause := valueError{Text: sentinel}
	errs := []error{
		&APIError{StatusCode: 500, Headers: http.Header{"Retry-After": {"2"}}, details: &errorDetails{body: body}},
		&DecodeError{StatusCode: 200, details: &errorDetails{body: body, cause: cause}},
		transportError(cause),
		&ValidationError{Reason: "limit must be from 1 to 25", details: &errorDetails{cause: cause}},
	}
	var logged bytes.Buffer
	logger := log.New(&logged, "", 0)
	for _, err := range errs {
		for _, arg := range []any{err, reflect.ValueOf(err).Elem().Interface()} {
			for _, format := range misusedFormats {
				text := fmt.Sprintf(format, arg)
				logger.Printf(format, arg)
				if format == misusedFormats[0] && !strings.Contains(text, "%!w(") {
					t.Fatalf("the misused verb was not reported, so the test checks nothing: %s", text)
				}
				for _, leak := range leaks() {
					if strings.Contains(text, leak) {
						t.Errorf("%q of %T shows %q: %s", format, arg, leak, text)
					}
				}
			}
		}
	}
	for _, leak := range leaks() {
		if strings.Contains(logged.String(), leak) {
			t.Errorf("log.Printf shows %q: %s", leak, logged.String())
		}
	}
}

// TestSlogRedactsSecrets: log/slog serializes the exported fields of a
// struct, so Config and APIResponse give it redacted summaries through
// LogValue. Client has no exported fields.
func TestSlogRedactsSecrets(t *testing.T) {
	body := json.RawMessage(`{"id":"` + sentinel + `"}`)
	rejected := Config{APIKey: sentinel, BaseURL: "https://user:" + sentinel + "@example.com"}
	valid := Config{APIKey: sentinel, BaseURL: "https://api.olostep.com", Timeout: time.Second, MaxResponseBytes: 8}
	typed := APIResponse[Resource]{Data: Resource{ID: sentinel, Result: body}, Raw: body, StatusCode: 200, Headers: http.Header{"Set-Cookie": {sentinel}}}
	raw := APIResponse[json.RawMessage]{Data: body, Raw: body, StatusCode: 201, Headers: http.Header{"Set-Cookie": {sentinel}}}
	client, err := NewClient(Config{APIKey: sentinel})
	if err != nil {
		t.Fatal(err)
	}
	apiErr := &APIError{StatusCode: 500, details: &errorDetails{body: body}}
	handlers := map[string]func(io.Writer) slog.Handler{
		"json": func(w io.Writer) slog.Handler { return slog.NewJSONHandler(w, nil) },
		"text": func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) },
	}
	for name, handler := range handlers {
		var out bytes.Buffer
		slog.New(handler(&out)).Info("startup",
			"config", rejected, "config_pointer", &rejected, "valid", valid, "response", typed,
			"response_pointer", &typed, "raw", raw, "client", client, "error", apiErr,
			slog.Group("nested", "config", valid, "response", &raw))
		for _, leak := range leaks() {
			if strings.Contains(out.String(), leak) {
				t.Errorf("%s handler shows %q: %s", name, leak, out.String())
			}
		}
	}
	var out bytes.Buffer
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "config", valid, "response", &typed, "rejected", rejected)
	for _, want := range []string{
		`"config":{"api_key":"[REDACTED]","base_url":"https://api.olostep.com","timeout":1000000000,"max_response_bytes":8}`,
		fmt.Sprintf(`"response":{"status_code":200,"raw_bytes":%d}`, len(body)),
		`"rejected":{"api_key":"[REDACTED]","base_url":"[INVALID]"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s in %s", want, out.String())
		}
	}
}

// TestErrorsLogTheirMessageOnly: log/slog serializes the exported fields
// of a struct value, so each error type gives it the message of Error
// through LogValue. Headers and the server status must not appear.
func TestErrorsLogTheirMessageOnly(t *testing.T) {
	headers := http.Header{"Set-Cookie": {"session=" + sentinel}}
	body := json.RawMessage(`{"detail":"` + sentinel + `"}`)
	errs := []error{
		&APIError{StatusCode: 500, Headers: headers, details: &errorDetails{body: body}},
		&DecodeError{StatusCode: 200, Headers: headers, Field: "total_urls", details: &errorDetails{body: body, cause: valueError{Text: sentinel}}},
		transportError(valueError{Text: sentinel}),
		&ValidationError{Reason: "limit must be from 1 to 25", details: &errorDetails{cause: valueError{Text: sentinel}}},
		&ResponseLimitError{StatusCode: 413, Limit: 8},
		&WaitTimeoutError{JobID: sentinel},
		&UnexpectedJobStateError{JobID: sentinel, Status: sentinel, response: &APIResponse[Resource]{Data: Resource{ID: sentinel, Result: body}, Raw: body, StatusCode: 200, Headers: headers}},
		&PaginationError{Reason: PaginationInvalidCursor, NextCursor: Ptr(int64(7))},
	}
	for _, err := range errs {
		var out bytes.Buffer
		value := reflect.ValueOf(err).Elem().Interface()
		slog.New(slog.NewJSONHandler(&out, nil)).Error("request failed", "error", value, "pointer", err)
		for _, leak := range leaks() {
			if strings.Contains(out.String(), leak) {
				t.Errorf("%T shows %q: %s", value, leak, out.String())
			}
		}
		message, _ := json.Marshal(err.Error())
		if strings.Count(out.String(), `:`+string(message)) != 2 {
			t.Errorf("%T: want the message twice, got %s", value, out.String())
		}
	}
}

// TestScrapeResultErrorsNeverShowTheResult checks that formatting and logging
// omit the result and cause. RawBody and Unwrap still give access to them.
func TestScrapeResultErrorsNeverShowTheResult(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		field string
	}{
		{`{"markdown_content":{"text":"` + sentinel + `"}}`, "markdown_content"},
		{`{"` + sentinel + `":true,"html_content":1}`, "html_content"},
		{`{"html_content":"` + sentinel + `","Html_Content":"x"}`, "html_content"},
		{`"` + sentinel + `"`, ""},
		{`{"markdown_content":"` + sentinel, ""},
		{`{"markdown_content":` + sentinel + `}`, ""},
	} {
		_, err := Resource{Result: json.RawMessage(tc.raw)}.ScrapeResult()
		var decodeErr *DecodeError
		if !errors.As(err, &decodeErr) || string(decodeErr.RawBody()) != tc.raw || errors.Unwrap(err) == nil {
			t.Fatalf("%s: expected a DecodeError with the result and a cause, got %v", tc.raw, err)
		}
		expectEqual(t, "field", decodeErr.Field, tc.field)
		want := "olostep: response could not be decoded"
		if tc.field != "" {
			want += fmt.Sprintf(": field %q", tc.field)
		}
		expectEqual(t, "message", err.Error(), want)
		for _, form := range forms(err) {
			for _, verb := range verbs {
				text := fmt.Sprintf(verb, form)
				for _, leak := range leaks() {
					if strings.Contains(text, leak) {
						t.Errorf("%s of %T shows %q: %s", verb, form, leak, text)
					}
				}
			}
		}
		var out bytes.Buffer
		slog.New(slog.NewJSONHandler(&out, nil)).Error("scrape failed", "error", err, "value", *decodeErr)
		for _, leak := range leaks() {
			if strings.Contains(out.String(), leak) {
				t.Errorf("log/slog shows %q: %s", leak, out.String())
			}
		}
	}
}

// TestConfigJSONLeavesTheKeyOut: the json:"-" tag keeps APIKey out of
// JSON for a Config, a named Config field, and an embedded Config, while
// the other fields, such as Region, marshal normally. JSON cannot set the
// key. The slog JSON handler shows no key either.
func TestConfigJSONLeavesTheKeyOut(t *testing.T) {
	config := Config{APIKey: sentinel, BaseURL: "https://api.olostep.com", Timeout: time.Second, MaxResponseBytes: 8}
	type named struct {
		Name    string
		Olostep Config
	}
	type embedded struct {
		Config
		Region string
	}
	values := map[string]any{
		"Config":         config,
		"*Config":        &config,
		"named field":    named{"app", config},
		"embedded field": embedded{config, "eu-west-1"},
	}
	for name, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(encoded), sentinel) || strings.Contains(string(encoded), "APIKey") {
			t.Errorf("%s shows the key: %s", name, encoded)
		}
		if !strings.Contains(string(encoded), `"BaseURL":"https://api.olostep.com"`) {
			t.Errorf("%s lost the other fields: %s", name, encoded)
		}
	}
	encoded, err := json.Marshal(embedded{config, "eu-west-1"})
	if err != nil || !strings.Contains(string(encoded), `"Region":"eu-west-1"`) {
		t.Errorf("the embedding struct lost Region: %s (%v)", encoded, err)
	}
	var decoded Config
	if err := json.Unmarshal([]byte(`{"APIKey":"from-json","apiKey":"x","BaseURL":"https://api.olostep.com"}`), &decoded); err != nil || decoded.APIKey != "" || decoded.BaseURL == "" {
		t.Errorf("JSON set the key: %+v (%v)", decoded.APIKey == "", err)
	}
	var out bytes.Buffer
	slog.New(slog.NewJSONHandler(&out, nil)).Info("startup", "named", named{"app", config}, "embedded", embedded{config, "eu-west-1"}, "config", config)
	for _, leak := range leaks() {
		if strings.Contains(out.String(), leak) {
			t.Errorf("slog shows %q: %s", leak, out.String())
		}
	}
	// A struct that embeds Config takes its promoted LogValue, so slog shows
	// the Config summary for it; the key stays out either way.
	if !strings.Contains(out.String(), `"Olostep":{"BaseURL":"https://api.olostep.com"`) || !strings.Contains(out.String(), `"config":{"api_key":"[REDACTED]"`) {
		t.Errorf("slog output: %s", out.String())
	}
	response, err := json.Marshal(APIResponse[json.RawMessage]{Data: json.RawMessage(`{"id":"mine"}`), StatusCode: 200})
	if err != nil || !strings.Contains(string(response), `"Data":{"id":"mine"}`) {
		t.Errorf("an APIResponse keeps its data in JSON: %s (%v)", response, err)
	}
}

// A custom transport cannot be written as JSON, so encoding/json leaves it
// out instead of failing on the whole Config.
func TestConfigJSONLeavesTheTransportOut(t *testing.T) {
	type settings struct {
		Config
		Region string
	}
	out, err := json.Marshal(settings{Config: Config{Transport: http.DefaultTransport}, Region: "eu"})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(out), "Transport") || !strings.Contains(string(out), `"Region":"eu"`) {
		t.Fatalf("unexpected JSON: %s", out)
	}
}

// TestClientInsideAStructHidesTheKey: fmt cannot call Format on a Client in
// an unexported field of another struct, so it prints the fields. The key
// sits behind a pointer, so fmt prints only an address.
func TestClientInsideAStructHidesTheKey(t *testing.T) {
	client, err := NewClient(Config{APIKey: sentinel})
	if err != nil {
		t.Fatal(err)
	}
	type service struct {
		name   string
		client Client
	}
	value := service{name: "service", client: *client}
	for _, out := range []string{fmt.Sprintf("%v", value), fmt.Sprintf("%+v", value), fmt.Sprintf("%#v", value)} {
		if strings.Contains(out, sentinel) {
			t.Errorf("the key leaked: %s", out)
		}
	}
}
