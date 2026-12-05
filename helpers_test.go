package olostep

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// jsonResponse is a canned response for an injected transport.
func jsonResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {jsonMediaType}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

// injectedClient returns a client whose transport is handler, with no sockets.
func injectedClient(t *testing.T, handler roundTripFunc) *Client {
	t.Helper()
	client, err := NewClient(Config{APIKey: "fixture-key", Transport: handler})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// refusingClient fails the test if a request reaches its transport.
func refusingClient(t *testing.T) *Client {
	t.Helper()
	return injectedClient(t, func(*http.Request) (*http.Response, error) {
		t.Error("validation reached the transport")
		return nil, errors.New("unexpected request")
	})
}

// recorder answers with one body after another and records each request.
type recorder struct {
	mu       sync.Mutex
	bodies   []string
	requests []*http.Request
	payloads [][]byte
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	payload, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	index := len(r.requests)
	r.requests = append(r.requests, req)
	r.payloads = append(r.payloads, payload)
	if index >= len(r.bodies) {
		index = len(r.bodies) - 1
	}
	return jsonResponse(req, http.StatusOK, r.bodies[index]), nil
}

// count returns the number of recorded requests.
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

// query returns the value of name in each recorded request.
func (r *recorder) query(name string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	values := make([]string, len(r.requests))
	for i, req := range r.requests {
		values[i] = req.URL.Query().Get(name)
	}
	return values
}

// recordingClient answers with bodies in order, with no sockets.
func recordingClient(t *testing.T, bodies ...string) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{bodies: bodies}
	client, err := NewClient(Config{APIKey: "fixture-key", Transport: rec})
	if err != nil {
		t.Fatal(err)
	}
	return client, rec
}

// loopbackClient starts a local HTTP server; use it only for real transport behavior.
func loopbackClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewClient(Config{APIKey: "fixture-key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, server
}

// decodeJSON decodes exactly one JSON document with exact numbers.
func decodeJSON(b []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing data after JSON value")
	}
	return value, nil
}

// sameJSON compares two JSON documents structurally: objects, arrays, and
// numbers stay distinct. An absent document (no bytes) equals only another
// absent document, not JSON null.
func sameJSON(got, want []byte) error {
	if len(got) == 0 || len(want) == 0 {
		if len(got) != len(want) {
			return fmt.Errorf("got %q, want %q", got, want)
		}
		return nil
	}
	g, err := decodeJSON(got)
	if err != nil {
		return fmt.Errorf("invalid JSON %s: %w", got, err)
	}
	w, err := decodeJSON(want)
	if err != nil {
		return fmt.Errorf("invalid expected JSON %s: %w", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		return fmt.Errorf("got %s, want %s", got, want)
	}
	return nil
}

func TestSameJSONKeepsAbsenceNullAndTrailingDataApart(t *testing.T) {
	for _, tc := range []struct{ got, want string }{{"", "null"}, {"null", ""}, {"{} {}", "{}"}, {"{}x", "{}"}, {"{}}", "{}"}, {"1", "1.0"}} {
		if sameJSON([]byte(tc.got), []byte(tc.want)) == nil {
			t.Errorf("sameJSON(%q, %q) matched", tc.got, tc.want)
		}
	}
	if err := sameJSON(nil, []byte{}); err != nil {
		t.Errorf("two absent bodies: %v", err)
	}
}

func mustDecode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("fixture request does not decode into %T: %v", value, err)
	}
	return value
}

func expectEqual[T comparable](t *testing.T, name string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}

func numberText(n *json.Number) string {
	if n == nil {
		return "<nil>"
	}
	return n.String()
}

func textOf(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// expectValidation fails the test unless err is a ValidationError.
func expectValidation(t *testing.T, name string, err error) {
	t.Helper()
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Errorf("%s: expected a validation error, got %v", name, err)
	}
}
