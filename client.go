// Package olostep is the Go client for the Olostep REST API: scrapes,
// batches, crawls, maps, answers, searches, and stored content.
//
// Every response keeps the complete JSON body, the HTTP status, and the
// headers. The client never retries a request on its own, and its default
// transport never sends a POST, PATCH, PUT, or DELETE request twice. Go's
// HTTP/1.1 transport can resend an idempotent GET on a reused connection
// that closed before any response arrived.
package olostep

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

// Version is the version of this SDK. The User-Agent header reports it.
const Version = "0.1.0"

// DefaultBaseURL is the origin of the Olostep API.
const DefaultBaseURL = "https://api.olostep.com"

// DefaultTimeout bounds a whole HTTP exchange when Config.Timeout is zero.
const DefaultTimeout = 90 * time.Second

// DefaultMaxResponseBytes limits a response body when Config.MaxResponseBytes is zero.
const DefaultMaxResponseBytes int64 = 32 << 20

// APIKeyEnvironmentVariable names the environment variable that NewClient
// reads when Config.APIKey is empty.
const APIKeyEnvironmentVariable = "OLOSTEP_API_KEY"

const (
	userAgent           = "olostep-go/" + Version
	jsonMediaType       = "application/json"
	bearerPrefix        = "Bearer "
	redactedValue       = "[REDACTED]"
	invalidValue        = "[INVALID]"
	maxPathDecodeRounds = 8
	maxResponseLimit    = int64(^uint64(0) >> 1)
)

// HTTP header names that the client sets or protects.
const (
	headerAuthorization      = "Authorization"
	headerProxyAuthorization = "Proxy-Authorization"
	headerHost               = "Host"
	headerAccept             = "Accept"
	headerUserAgent          = "User-Agent"
	headerContentType        = "Content-Type"
)

// allowedMethods are the HTTP methods that RawRequest accepts.
var allowedMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPatch: true, http.MethodPut: true,
	http.MethodDelete: true, http.MethodHead: true, http.MethodOptions: true,
}

// reservedHeaders are set by the client and cannot be overridden by a caller.
var reservedHeaders = []string{headerAuthorization, headerProxyAuthorization, headerHost}

// Config is copied by NewClient. Timeout bounds the entire HTTP exchange,
// including reading the response body. Zero values select the defaults.
//
// APIKey is a plain string field. Printing a Config value directly with fmt
// redacts it, but fmt cannot call Format on an unexported field of your own
// struct, so a Config stored there prints the key. Do not log a Config with
// fmt, or a struct that holds one, unless you print the Config value itself.
//
// encoding/json leaves APIKey out (json:"-"), also when a Config is a named
// or an embedded field of a struct that you encode or log as JSON. For the
// same reason, JSON cannot set the key in a Config: use OLOSTEP_API_KEY or
// set APIKey in code. Transport is left out of JSON as well. JSON shows
// BaseURL exactly as set; for diagnostics, log the Config itself with
// log/slog, which shows only the safe origin. An APIResponse,
// in contrast, marshals to JSON with its data, because the data belongs to
// the caller.
//
// Keep a Config in a named field of your own structs. If you embed it
// without a name, its Format and LogValue methods also format the outer
// struct, so fmt and log/slog show only the Config summary for it.
type Config struct {
	// APIKey authenticates every request. When it is empty, NewClient reads
	// the OLOSTEP_API_KEY environment variable.
	APIKey string `json:"-"`
	// BaseURL is an origin such as https://api.olostep.com, without a path.
	BaseURL string
	// Timeout bounds each HTTP exchange. Zero selects DefaultTimeout.
	Timeout time.Duration
	// MaxResponseBytes limits each response body. Zero selects DefaultMaxResponseBytes.
	MaxResponseBytes int64
	// Transport is an optional trusted HTTP adapter, for tests or custom TLS
	// and proxy settings. It replaces the default transport. A nil pointer or
	// a nil function in the interface is refused. The transport must respect
	// request contexts and must not send a POST, PATCH, PUT, or DELETE
	// request more than once.
	Transport http.RoundTripper `json:"-"`
}

// Format prints the configuration for every fmt verb. It redacts the API
// key, and it prints BaseURL only when NewClient would accept it, so that
// a rejected URL with credentials never appears.
func (c Config) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "olostep.Config{APIKey:%s BaseURL:%s Timeout:%s MaxResponseBytes:%d}", c.redactedKey(), c.safeBaseURL(), c.Timeout, c.MaxResponseBytes)
}

// LogValue gives log/slog a redacted summary: whether a key is set, the
// accepted origin, the timeout, and the response limit. It never returns
// the API key or a rejected URL.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("api_key", c.redactedKey()),
		slog.String("base_url", c.safeBaseURL()),
		slog.Duration("timeout", c.Timeout),
		slog.Int64("max_response_bytes", c.MaxResponseBytes),
	)
}

// redactedKey is [REDACTED] when an API key is set, and empty otherwise.
func (c Config) redactedKey() string {
	if c.APIKey == "" {
		return ""
	}
	return redactedValue
}

// safeBaseURL is the origin that NewClient would use, [INVALID] for a
// rejected URL, and empty when BaseURL is empty.
func (c Config) safeBaseURL() string {
	if c.BaseURL == "" {
		return ""
	}
	if origin, err := baseOrigin(c.BaseURL); err == nil {
		return origin
	}
	return invalidValue
}

// Client calls the Olostep API. Create it with NewClient. It is safe for
// concurrent use. Its API key and transport are private, and printing a
// client never shows the key.
type Client struct {
	// key sits behind a pointer, so that fmt prints only an address when it
	// cannot call Format, for example for a Client in an unexported field
	// of your own struct.
	key      *string
	base     string
	http     *http.Client
	maxBytes int64
}

// Format prints the client without its API key, for every fmt verb, so that
// logging a client cannot leak the key.
func (c Client) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "olostep.Client{BaseURL:%q}", c.base)
}

// APIResponse keeps a typed view of a response and the complete JSON body.
// Fields without a typed field in Data stay available in Raw.
type APIResponse[T any] struct {
	// Data is the typed view of the body. For RawRequest, it is the body itself.
	Data T
	// Raw is the complete response body, including fields that Data does not model.
	Raw json.RawMessage
	// StatusCode is the HTTP status code of the response.
	StatusCode int
	// Headers are the HTTP headers of the response.
	Headers http.Header
}

// Format prints the status code and the size of the body for every fmt
// verb. It never prints Data, the body, or the headers. Read the fields to
// see them.
func (r APIResponse[T]) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "olostep.APIResponse{StatusCode:%d Raw:%d bytes}", r.StatusCode, len(r.Raw))
}

// LogValue gives log/slog the status code and the size of the body. It
// never returns Data, Raw, or Headers.
func (r APIResponse[T]) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("status_code", r.StatusCode), slog.Int("raw_bytes", len(r.Raw)))
}

// NewClient uses Config.APIKey, or OLOSTEP_API_KEY when APIKey is empty.
// BaseURL must be an HTTPS origin. Plain HTTP is accepted only for a
// literal loopback IP address, such as http://127.0.0.1:8080 for a local
// test server, so that the key cannot travel in clear text to another
// host. A host name such as localhost is refused for plain HTTP, because
// name resolution can point it elsewhere. Plain HTTP requests never use a
// proxy.
func NewClient(cfg Config) (*Client, error) {
	key, err := apiKey(cfg.APIKey)
	if err != nil {
		return nil, err
	}
	base, err := baseOrigin(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	timeout, maxBytes, err := limits(cfg)
	if err != nil {
		return nil, err
	}
	if isNilTransport(cfg.Transport) {
		return nil, invalid("transport must not be a nil pointer or a nil function; leave Config.Transport nil to use the default transport")
	}
	httpClient := &http.Client{Transport: transport(cfg.Transport), Timeout: timeout, CheckRedirect: refuseRedirects}
	return &Client{key: &key, base: base, maxBytes: maxBytes, http: httpClient}, nil
}

func apiKey(configured string) (string, error) {
	key := configured
	if key == "" {
		key = os.Getenv(APIKeyEnvironmentVariable)
	}
	if key == "" {
		return "", invalid("a nonempty API key is required")
	}
	if strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", invalid("the API key must not contain whitespace or control characters")
	}
	return key, nil
}

func baseOrigin(configured string) (string, error) {
	base := configured
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || !isOrigin(u, base) {
		return "", invalid("base URL must be an origin without credentials, path, query, or fragment")
	}
	if !allowedScheme(u) {
		return "", invalid("base URL must use https://; plain http:// is allowed only for a literal loopback IP address, such as http://127.0.0.1:8080 instead of http://localhost:8080")
	}
	// url.URL.String keeps the escaping of the host, such as the zone of a
	// scoped IPv6 address.
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String(), nil
}

// isNilTransport reports whether a non-nil interface holds a nil pointer,
// function, or other nil value, which would panic on first use.
func isNilTransport(t http.RoundTripper) bool {
	if t == nil {
		return false
	}
	v := reflect.ValueOf(t)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}

// isOrigin reports whether the URL is a host with no credentials, path, query, or fragment.
func isOrigin(u *url.URL, raw string) bool {
	hasHost := u.Hostname() != ""
	noCredentials := u.User == nil
	noQuery := u.RawQuery == "" && !u.ForceQuery
	noFragment := !strings.Contains(raw, "#")
	noPath := u.Opaque == "" && (u.Path == "" || u.Path == "/")
	return hasHost && noCredentials && noQuery && noFragment && noPath
}

func allowedScheme(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && isLoopbackIP(u.Hostname())
}

// isLoopbackIP reports whether host is a literal loopback IP address, in
// 127.0.0.0/8 or ::1. A host name is never a loopback IP address here,
// because the resolver can map it to any address.
func isLoopbackIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func limits(cfg Config) (time.Duration, int64, error) {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < 0 {
		return 0, 0, invalid("timeout must be positive")
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	if maxBytes < 1 || maxBytes == maxResponseLimit {
		return 0, 0, invalid("response limit must be positive and finite")
	}
	return timeout, maxBytes, nil
}

// Close releases idle connections. In-flight requests keep their own context.
// Close does nothing on a client that NewClient did not create.
func (c *Client) Close() {
	if c == nil || c.http == nil {
		return
	}
	c.http.CloseIdleConnections()
}

// RawRequest sends a JSON request to this client's origin, for JSON
// endpoints and fields that the typed methods do not cover. It reads the
// whole response body, so it does not suit streams such as server-sent
// events. path is a route that the
// caller controls: an absolute path on the origin. RawRequest refuses
// absolute URLs and traversal, but it does not check the IDs inside the
// path, as the typed methods do. It also refuses overrides of the
// Authorization, Proxy-Authorization, and Host headers.
//
// For any 2xx status, an empty response body gives an empty Raw and Data.
// A body that is not empty must be one JSON value, such as an object,
// an array, or null; otherwise RawRequest returns DecodeError.
func (c *Client) RawRequest(ctx context.Context, method, path string, query url.Values, body any, headers http.Header) (*APIResponse[json.RawMessage], error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	return request[json.RawMessage](ctx, c, call{method: method, path: path, query: query, body: body, headers: headers})
}

// call is one HTTP request that the client sends.
type call struct {
	method  string
	path    string
	query   url.Values
	body    any
	headers http.Header
	// required lists the response fields that the API contract requires.
	required []field
}

// exchange is a successful HTTP response, read in full.
type exchange struct {
	status  int
	headers http.Header
	body    []byte
}

func request[T any](ctx context.Context, c *Client, call call) (*APIResponse[T], error) {
	httpRequest, err := c.newRequest(ctx, call)
	if err != nil {
		return nil, err
	}
	response, err := c.send(httpRequest)
	if err != nil {
		return nil, err
	}
	return decode[T](call.required, response)
}

func (c *Client) newRequest(ctx context.Context, call call) (*http.Request, error) {
	if err := c.checkCall(ctx, call); err != nil {
		return nil, err
	}
	data, err := encodeBody(call.body)
	if err != nil {
		return nil, err
	}
	endpoint := c.base + call.path
	if len(call.query) > 0 {
		endpoint += "?" + call.query.Encode()
	}
	mutation := mutatingMethods[call.method]
	if mutation {
		ctx = context.WithValue(ctx, attemptsKey{}, new(atomic.Int32))
	}
	req, err := http.NewRequestWithContext(ctx, call.method, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, invalid("request cannot be constructed")
	}
	// Without GetBody, the standard transport cannot replay a mutation body.
	if mutation {
		req.GetBody = nil
	}
	// Add canonicalizes each caller key, so that Set below replaces a
	// caller's "content-type" or "accept" instead of sending a second one.
	req.Header = make(http.Header)
	for name, values := range call.headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set(headerAuthorization, bearerPrefix+*c.key)
	req.Header.Set(headerAccept, jsonMediaType)
	req.Header.Set(headerUserAgent, userAgent)
	if call.body != nil {
		req.Header.Set(headerContentType, jsonMediaType)
	}
	return req, nil
}

func (c *Client) checkCall(ctx context.Context, call call) error {
	if c == nil || c.http == nil {
		return invalid("client is not initialized; create it with NewClient")
	}
	if ctx == nil {
		return invalid("context must not be nil")
	}
	if !allowedMethods[call.method] {
		return invalid("unsupported HTTP method")
	}
	if call.method == http.MethodHead && call.body != nil {
		return invalid("a HEAD request cannot have a body")
	}
	for name := range call.headers {
		for _, reserved := range reservedHeaders {
			if strings.EqualFold(name, reserved) {
				return invalid("reserved request header")
			}
		}
	}
	return nil
}

func encodeBody(body any) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, &ValidationError{Reason: "request body must be JSON serializable", details: &errorDetails{cause: err}}
	}
	return data, nil
}

func (c *Client) send(req *http.Request) (exchange, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return exchange{}, transportError(err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if err != nil {
		return exchange{}, transportError(err)
	}
	if int64(len(payload)) > c.maxBytes {
		return exchange{}, &ResponseLimitError{resp.StatusCode, c.maxBytes}
	}
	headers := resp.Header.Clone()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return exchange{}, &APIError{resp.StatusCode, headers, &errorDetails{body: payload}}
	}
	return exchange{resp.StatusCode, headers, payload}, nil
}
