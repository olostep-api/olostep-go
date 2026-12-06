package olostep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestErrorsAreTypedRedactedAndNotRetried(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			var n atomic.Int32
			c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
				n.Add(1)
				response := jsonResponse(r, http.StatusInternalServerError, `{"detail":"private-response-body"}`)
				response.Header.Set("Retry-After", "2")
				return response, nil
			})
			_, err := c.RawRequest(context.Background(), method, "/v1/batches", nil, map[string]string{"task": "x"}, nil)
			var api *APIError
			if !errors.As(err, &api) || api.StatusCode != http.StatusInternalServerError || api.Headers.Get("Retry-After") != "2" {
				t.Fatal("API error metadata missing")
			}
			if strings.Contains(err.Error(), "private-response-body") || strings.Contains(err.Error(), "fixture-key") {
				t.Fatal("error leaked secret content")
			}
			if !strings.Contains(string(api.RawBody()), "private-response-body") {
				t.Fatal("explicit raw access lost")
			}
			expectEqual(t, "requests", n.Load(), int32(1))
		})
	}
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		return jsonResponse(r, http.StatusOK, "private invalid JSON"), nil
	})
	_, err := c.GetBatch(context.Background(), "batch_x")
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) || strings.Contains(err.Error(), "private") {
		t.Fatal("decode error not safe/typed")
	}
}

// TestMutationsAreNeverSentTwice sends each mutation on a reused keep-alive
// connection that the server closes after it reads the request. The
// standard transport resends a request without a body on such a failure
// when it carries an Idempotency-Key or X-Idempotency-Key header.
func TestMutationsAreNeverSentTwice(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		for _, body := range []any{nil, map[string]string{"reason": "test"}} {
			for _, header := range []string{"Idempotency-Key", "X-Idempotency-Key"} {
				name := fmt.Sprintf("%s/body=%t/%s", method, body != nil, header)
				t.Run(name, func(t *testing.T) {
					var mu sync.Mutex
					var mutations []string
					var warmUp string
					client, _ := loopbackClient(t, func(w http.ResponseWriter, r *http.Request) {
						mu.Lock()
						if r.Method == http.MethodGet {
							warmUp = r.RemoteAddr
							mu.Unlock()
							_, _ = io.WriteString(w, "{}")
							return
						}
						mutations = append(mutations, r.RemoteAddr)
						first := len(mutations) == 1
						mu.Unlock()
						if !first {
							_, _ = io.WriteString(w, "{}")
							return
						}
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
					})
					ctx := context.Background()
					if _, err := client.RawRequest(ctx, http.MethodGet, "/v1/batches/batch_x", nil, nil, nil); err != nil {
						t.Fatal(err)
					}
					_, err := client.RawRequest(ctx, method, "/v1/batches/batch_x/cancel", nil, body, http.Header{header: {"key-1"}})
					var transportErr *TransportError
					if !errors.As(err, &transportErr) {
						t.Fatalf("expected a transport error, got %v", err)
					}
					mu.Lock()
					defer mu.Unlock()
					if len(mutations) != 1 {
						t.Fatalf("the mutation was sent %d times", len(mutations))
					}
					if mutations[0] != warmUp {
						t.Fatalf("the mutation did not use the reused connection: %s, %s", mutations[0], warmUp)
					}
				})
			}
		}
	}
}

// TestSendOnceAllowsOneAttemptPerMutation: sendOnce refuses the second
// attempt of a mutation only. A GET may have a second attempt, because Go's
// HTTP/1.1 transport resends an idempotent request on a reused connection
// that closed before any response arrived; the README states this.
func TestSendOnceAllowsOneAttemptPerMutation(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		c := &Client{key: Ptr("k"), base: "https://api.olostep.com", http: &http.Client{}}
		req, err := c.newRequest(context.Background(), call{method: method, path: "/v1/maps"})
		if err != nil {
			t.Fatal(err)
		}
		_, first := sendOnce(req)
		_, second := sendOnce(req)
		if first != nil {
			t.Errorf("%s: first attempt refused: %v", method, first)
		}
		if mutation := method != http.MethodGet; mutation != errors.Is(second, errSecondAttempt) {
			t.Errorf("%s: second attempt: %v", method, second)
		}
	}
}

// TestDefaultTransportUsesHTTP1 checks that the default transport cannot use
// HTTP/2, whose retries bypass sendOnce, even when the server offers it.
func TestDefaultTransportUsesHTTP1(t *testing.T) {
	transport := newTransport()
	if transport.ForceAttemptHTTP2 || transport.TLSNextProto == nil || len(transport.TLSNextProto) != 0 {
		t.Fatal("HTTP/2 is not disabled")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Proto)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	tlsConfig := server.Client().Transport.(*http.Transport).TLSClientConfig
	offered := &http.Transport{TLSClientConfig: tlsConfig.Clone(), ForceAttemptHTTP2: true}
	transport.TLSClientConfig = tlsConfig.Clone()
	for name, tc := range map[string]struct {
		rt   *http.Transport
		want string
	}{"server offers HTTP/2": {offered, "HTTP/2.0"}, "default transport": {transport, "HTTP/1.1"}} {
		response, err := (&http.Client{Transport: tc.rt}).Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		proto, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		tc.rt.CloseIdleConnections()
		expectEqual(t, name, string(proto), tc.want)
	}
}

// proxyChildVariable marks the child process of
// TestLoopbackHostsBypassEnvironmentProxies.
const proxyChildVariable = "OLOSTEP_TEST_PROXY_CHILD"

// TestLoopbackHostsBypassEnvironmentProxies sets HTTP_PROXY and sends a
// plain HTTP request to a loopback IP address. No request may reach the
// proxy, because it would see the API key in clear text. The test runs in
// a child process, because the standard library reads the proxy variables
// only once per process.
func TestLoopbackHostsBypassEnvironmentProxies(t *testing.T) {
	if os.Getenv(proxyChildVariable) != "1" {
		child := exec.Command(os.Args[0], "-test.run=^TestLoopbackHostsBypassEnvironmentProxies$", "-test.count=1", "-test.v")
		child.Env = append(os.Environ(), proxyChildVariable+"=1")
		output, err := child.CombinedOutput()
		if err != nil || !strings.Contains(string(output), "--- PASS") {
			t.Fatalf("child process: %v\n%s", err, output)
		}
		return
	}
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("the proxy received the API key")
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"127.0.0.1"} {
		client, err := NewClient(Config{APIKey: "fixture-key", BaseURL: "http://" + net.JoinHostPort(host, port)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.RawRequest(context.Background(), http.MethodGet, "/v1/maps", nil, nil, nil); err != nil {
			t.Errorf("%s: %v", host, err)
		}
		client.Close()
	}
	expectEqual(t, "requests through the proxy", proxied.Load(), int32(0))
}

func TestConnectionFailureIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	c, _ := loopbackClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	})
	_, err := c.CreateBatch(context.Background(), BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}})
	var transportErr *TransportError
	if !errors.As(err, &transportErr) {
		t.Fatalf("expected a transport error, got %v", err)
	}
	expectEqual(t, "requests", calls.Load(), int32(1))
}

func TestNoRedirectCredentialForwarding(t *testing.T) {
	var calls atomic.Int32
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		response := jsonResponse(r, http.StatusFound, "")
		response.Header.Set("Location", "https://elsewhere.example/steal")
		return response, nil
	})
	_, err := c.GetScrape(context.Background(), "scrape_x")
	var api *APIError
	if !errors.As(err, &api) || api.StatusCode != http.StatusFound || calls.Load() != 1 {
		t.Fatal("redirect followed or wrong error")
	}
}

func TestResponseBodyLimitIsEnforced(t *testing.T) {
	c, err := NewClient(Config{APIKey: "x", MaxResponseBytes: 8, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(r, http.StatusOK, `{"content":"too large for the caller's configured limit"}`), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetScrape(context.Background(), "scrape_x")
	var limit *ResponseLimitError
	if !errors.As(err, &limit) || limit.Limit != 8 || limit.StatusCode != http.StatusOK {
		t.Fatal("response limit did not stop oversized body")
	}
}

func TestTypedOperationsNeedAJSONObject(t *testing.T) {
	respond := func(status int, body string) *Client {
		return injectedClient(t, func(r *http.Request) (*http.Response, error) { return jsonResponse(r, status, body), nil })
	}
	for _, tc := range []struct {
		status int
		body   string
	}{{200, "null"}, {200, "[]"}, {200, "\"text\""}, {200, "1"}, {200, ""}, {204, ""}, {205, ""}, {201, "   "}} {
		_, err := respond(tc.status, tc.body).GetBatch(context.Background(), "batch_x")
		var decodeErr *DecodeError
		if !errors.As(err, &decodeErr) || !errors.Is(err, errNotJSONObject) {
			t.Errorf("typed operation accepted %d %q: %v", tc.status, tc.body, err)
		}
	}
	_, err := respond(http.StatusOK, "{}").CreateBatch(context.Background(), BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}})
	if !errors.Is(err, errMissingField) {
		t.Errorf("200 {} was accepted for CreateBatch: %v", err)
	}
}

// TestRawRequestEmptyBodyRule: any 2xx status with an empty body succeeds
// with an empty Raw; a body that is not empty must be one JSON value.
func TestRawRequestEmptyBodyRule(t *testing.T) {
	respond := func(status int, body string) (*APIResponse[json.RawMessage], error) {
		c := injectedClient(t, func(r *http.Request) (*http.Response, error) { return jsonResponse(r, status, body), nil })
		return c.RawRequest(context.Background(), http.MethodPost, "/v1/batches/batch_x/cancel", nil, nil, nil)
	}
	for _, status := range []int{200, 201, 202, 204, 205} {
		r, err := respond(status, "")
		if err != nil || len(r.Raw) != 0 || len(r.Data) != 0 || r.StatusCode != status {
			t.Errorf("%d without a body: %+v (%v)", status, r, err)
		}
	}
	for _, body := range []string{"null", "[]", "{}", "\"text\"", "1.5"} {
		r, err := respond(http.StatusOK, body)
		if err != nil || string(r.Raw) != body || string(r.Data) != body {
			t.Errorf("raw request refused %s: %v", body, err)
		}
	}
	for _, body := range []string{"not json", "{} {}", "   "} {
		var decodeErr *DecodeError
		if _, err := respond(http.StatusOK, body); !errors.As(err, &decodeErr) {
			t.Errorf("raw request accepted %q: %v", body, err)
		}
	}
}

func TestHeadRequests(t *testing.T) {
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodHead {
			t.Errorf("method: %s", r.Method)
		}
		return jsonResponse(r, http.StatusOK, ""), nil
	})
	response, err := c.RawRequest(context.Background(), http.MethodHead, "/v1/maps", nil, nil, nil)
	if err != nil || len(response.Raw) != 0 || response.StatusCode != http.StatusOK {
		t.Fatalf("HEAD response: %+v (%v)", response, err)
	}
	_, err = refusingClient(t).RawRequest(context.Background(), http.MethodHead, "/v1/maps", nil, map[string]string{"x": "y"}, nil)
	expectValidation(t, "HEAD with a body", err)
}

func TestBodyEncodingErrorKeepsCause(t *testing.T) {
	_, err := refusingClient(t).RawRequest(context.Background(), http.MethodPost, "/v1/maps", nil, map[string]any{"x": make(chan int)}, nil)
	var validation *ValidationError
	var unsupported *json.UnsupportedTypeError
	if !errors.As(err, &validation) || !errors.As(err, &unsupported) {
		t.Fatalf("encoding cause lost: %v", err)
	}
}

func TestInjectedTransportAndNumberSchemaResponses(t *testing.T) {
	var calls atomic.Int32
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.String() != "https://api.olostep.com/v1/batches/batch_x" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("injected adapter did not receive canonical request")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("client timeout was lost around injected adapter")
		}
		return jsonResponse(r, http.StatusOK, `{"id":"batch_x","object":"batch","status":"in_progress","created":1,"total_urls":3.0,"completed_urls":2,"pages_count":4e0,"credits_consumed":1e0}`), nil
	})
	r, err := c.GetBatch(context.Background(), "batch_x")
	if err != nil {
		t.Fatal(err)
	}
	expectEqual(t, "total_urls", numberText(r.Data.TotalURLs), "3.0")
	expectEqual(t, "pages_count", numberText(r.Data.PagesCount), "4e0")
	expectEqual(t, "credits_consumed", numberText(r.Data.CreditsConsumed), "1e0")
	expectEqual(t, "calls", calls.Load(), int32(1))
}

// blockingTransport waits for the request context to end.
func blockingTransport(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestCancellationAndRequestTimeout(t *testing.T) {
	c := injectedClient(t, blockingTransport)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.GetBatch(ctx, "batch_x")
	if !errors.Is(err, context.DeadlineExceeded) || !IsTimeout(err) {
		t.Fatalf("context deadline not propagated: %v", err)
	}
	c2, err := NewClient(Config{APIKey: "x", Timeout: 20 * time.Millisecond, Transport: roundTripFunc(blockingTransport)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.GetBatch(context.Background(), "batch_x"); !IsTimeout(err) {
		t.Fatalf("finite HTTP timeout missing: %v", err)
	}
}

func TestExplicitCancellation(t *testing.T) {
	started := make(chan struct{})
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		close(started)
		return blockingTransport(r)
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, err := c.GetBatch(ctx, "batch_x")
	var transportErr *TransportError
	if !errors.As(err, &transportErr) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation not reported: %v", err)
	}
}

// slowBody returns part of a body and then waits for the request context.
// It records whether the context was still live when the blocking read began.
type slowBody struct {
	ctx        context.Context
	started    chan struct{}
	once       sync.Once
	sent       bool
	liveAtRead bool
}

func (b *slowBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, `{"id":`), nil
	}
	b.once.Do(func() {
		b.liveAtRead = b.ctx.Err() == nil
		close(b.started)
	})
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *slowBody) Close() error { return nil }

// TestTimeoutWhileReadingBody proves that the request context was live
// when the headers arrived and when the blocking body read began, so the
// client timeout ended the exchange during the body read.
func TestTimeoutWhileReadingBody(t *testing.T) {
	body := &slowBody{started: make(chan struct{})}
	c, err := NewClient(Config{APIKey: "x", Timeout: 200 * time.Millisecond, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		body.ctx = r.Context()
		response := jsonResponse(r, http.StatusOK, "")
		response.Body = body
		return response, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetBatch(context.Background(), "batch_x")
	select {
	case <-body.started:
	default:
		t.Fatal("the body read did not start")
	}
	if !body.liveAtRead {
		t.Fatal("the deadline ended before the body read began")
	}
	var transportErr *TransportError
	if !errors.As(err, &transportErr) || !IsTimeout(err) {
		t.Fatalf("body deadline not enforced: %v", err)
	}
}

// TestNumberFieldsRefuseStrings: an optional count written as a string,
// such as "credits_consumed": "1", is not a JSON number.
func TestNumberFieldsRefuseStrings(t *testing.T) {
	base := `"id":"batch_x","object":"batch","status":"in_progress","created":1,"total_urls":1,"completed_urls":0`
	for _, name := range []string{"credits_consumed", "pages_count"} {
		c, _ := recordingClient(t, "{"+base+fmt.Sprintf(`,%q:"1"}`, name))
		var decodeErr *DecodeError
		if _, err := c.GetBatch(context.Background(), "batch_x"); !errors.As(err, &decodeErr) || decodeErr.Field != name {
			t.Errorf("expected a DecodeError for %s, got %v", name, err)
		}
	}
	c, _ := recordingClient(t, "{"+base+`,"credits_consumed":null,"pages_count":4e0}`)
	r, err := c.GetBatch(context.Background(), "batch_x")
	if err != nil || r.Data.CreditsConsumed != nil || numberText(r.Data.PagesCount) != "4e0" {
		t.Fatalf("numbers and null: %+v (%v)", r, err)
	}
}

// TestDecodeErrorField checks the field name and the cause on typed responses.
func TestDecodeErrorField(t *testing.T) {
	const batch = `"object":"batch","status":"in_progress","created":1,"completed_urls":0`
	for _, tc := range []struct {
		name  string
		body  string
		field string
		cause error
	}{
		{"missing", `{"total_urls":2,` + batch + `}`, "id", errMissingField},
		{"null", `{"id":null,"total_urls":2,` + batch + `}`, "id", errMissingField},
		{"wrong type", `{"id":1,"total_urls":2,` + batch + `}`, "id", errWrongFieldType},
		{"case clash", `{"id":"b","ID":"other","total_urls":2,` + batch + `}`, "id", errAmbiguousField},
		{"string count", `{"id":"b","total_urls":"2",` + batch + `}`, "total_urls", errWrongFieldType},
		{"batch error object", `{"id":"b","total_urls":2,"error":1,` + batch + `}`, "error", errNotJSONObject},
		{"batch error field", `{"id":"b","total_urls":2,"error":{"type":"storage_write_failed"},` + batch + `}`, "error.message", errMissingField},
		{"non-object body", `[]`, "", errNotJSONObject},
		{"unknown key", `{"` + sentinel + `":true,"total_urls":2,` + batch + `}`, "id", errMissingField},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := recordingClient(t, tc.body)
			_, err := c.GetBatch(context.Background(), "b")
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) || !errors.Is(err, tc.cause) {
				t.Fatalf("expected a DecodeError with cause %v, got %v", tc.cause, err)
			}
			expectEqual(t, "field", decodeErr.Field, tc.field)
		})
	}
}

// TestDecodeErrorFieldInNestedModels: a JSON type error inside a batch item
// or a crawl page names the field with its full path, not a field of the
// enclosing page.
func TestDecodeErrorFieldInNestedModels(t *testing.T) {
	const item = `{"custom_id":"c","retrieve_id":"r","url":"https://example.com","status":false}`
	const page = `{"id":"p","retrieve_id":"r","url":"https://example.com","is_external":"no"}`
	for _, tc := range []struct {
		field string
		send  func(*Client) error
		body  string
	}{
		{"items.status", func(c *Client) error {
			_, err := c.ListBatchItems(context.Background(), "b", BatchItemsParams{})
			return err
		}, `{"id":"b","object":"batch","status":"completed","items":[` + item + `],"items_count":1,"cursor":null}`},
		{"pages.is_external", func(c *Client) error {
			_, err := c.ListCrawlPages(context.Background(), "c", CrawlPagesParams{})
			return err
		}, `{"crawl_id":"c","object":"crawl","status":"completed","pages":[` + page + `],"pages_count":1,"cursor":null}`},
	} {
		c, _ := recordingClient(t, tc.body)
		var decodeErr *DecodeError
		if err := tc.send(c); !errors.As(err, &decodeErr) {
			t.Fatalf("%s: expected a DecodeError, got %v", tc.field, err)
		}
		expectEqual(t, "field", decodeErr.Field, tc.field)
	}
}

func TestDecodeErrorKeepsJSONFieldPath(t *testing.T) {
	type response struct {
		Entries []struct {
			Count int64 `json:"count"`
		} `json:"entries"`
	}
	for _, field := range []string{"count", "COUNT"} {
		body := []byte(fmt.Sprintf(`{"entries":[{%q:"2"}]}`, field))
		_, err := decode[response](nil, exchange{status: http.StatusOK, body: body})
		var decodeErr *DecodeError
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &decodeErr) || !errors.As(err, &typeErr) {
			t.Fatalf("expected a DecodeError with a JSON type error, got %v", err)
		}
		expectEqual(t, "field", decodeErr.Field, "entries.count")
	}
}

func TestMapURLDecodeErrorField(t *testing.T) {
	for _, urls := range []string{`[null]`, `[42]`} {
		c, _ := recordingClient(t, `{"id":"map_a","urls_count":1,"urls":`+urls+`}`)
		_, err := c.GetMap(context.Background(), "map_a")
		var decodeErr *DecodeError
		if !errors.As(err, &decodeErr) || decodeErr.Field != "urls" {
			t.Errorf("urls = %s: expected a DecodeError for urls, got %v", urls, err)
		}
	}
}

// TestPlainHTTPOnlyForLiteralLoopbackIPs: a host name, also localhost, can
// resolve to any address, so plain HTTP is refused for every host name.
// The error suggests 127.0.0.1.
func TestPlainHTTPOnlyForLiteralLoopbackIPs(t *testing.T) {
	for _, base := range []string{
		"http://localhost", "http://localhost:8080", "http://LOCALHOST:8080", "http://LocalHost", "http://localhost.",
		"http://localtest.me", "http://127.0.0.1.nip.io", "http://example.com", "http://10.0.0.1", "http://0.0.0.0", "http://[::]:8080",
	} {
		_, err := NewClient(Config{APIKey: "x", BaseURL: base})
		expectValidation(t, base, err)
		if err != nil && !strings.Contains(err.Error(), "http://127.0.0.1") {
			t.Errorf("%s: the message does not suggest http://127.0.0.1: %v", base, err)
		}
	}
	for _, base := range []string{
		"http://127.0.0.1", "http://127.0.0.1:8080", "http://127.1.2.3:80", "http://[::1]:8080", "http://[::ffff:127.0.0.1]",
		"https://localhost", "https://LOCALHOST:8443", "https://api.olostep.com",
	} {
		if _, err := NewClient(Config{APIKey: "x", BaseURL: base}); err != nil {
			t.Errorf("%s refused: %v", base, err)
		}
	}
}

// TestOversizedErrorResponseKeepsItsStatus: the size limit applies before
// the status check, so an oversized 413 from a gateway is a
// ResponseLimitError with the status that the client received.
func TestOversizedErrorResponseKeepsItsStatus(t *testing.T) {
	c, err := NewClient(Config{APIKey: "x", MaxResponseBytes: 16, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(r, http.StatusRequestEntityTooLarge, strings.Repeat("x", 64)), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CreateBatch(context.Background(), BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}})
	var limit *ResponseLimitError
	if !errors.As(err, &limit) || limit.StatusCode != http.StatusRequestEntityTooLarge || limit.Limit != 16 {
		t.Fatalf("expected a ResponseLimitError with status 413, got %v", err)
	}
}

// TestTypedFieldsComeOnlyFromExactKeys: encoding/json matches keys without
// regard to letter case. A key that differs from a modeled name only in
// case is refused, so the typed ID cannot come from "ID" when "id" was
// checked.
func TestTypedFieldsComeOnlyFromExactKeys(t *testing.T) {
	batch := `"id":"batch_a","object":"batch","status":"in_progress","created":1,"total_urls":1,"completed_urls":0`
	for _, extra := range []string{`"ID":"batch_b"`, `"Id":"batch_b"`, `"STATUS":"completed"`, `"Metadata":{}`, `"Credits_Consumed":1`} {
		c, _ := recordingClient(t, "{"+batch+","+extra+"}")
		_, err := c.GetBatch(context.Background(), "batch_a")
		var decodeErr *DecodeError
		if !errors.As(err, &decodeErr) || !errors.Is(err, errAmbiguousField) {
			t.Errorf("%s accepted: %v", extra, err)
		}
	}
	page := `{"id":"b","object":"batch","status":"completed","items_count":1,"items":[{"custom_id":"a","retrieve_id":"r","url":"u","Custom_ID":"b"}]}`
	c, _ := recordingClient(t, page)
	if _, err := c.ListBatchItems(context.Background(), "batch_a", BatchItemsParams{}); !errors.Is(err, errAmbiguousField) {
		t.Errorf("a batch item with Custom_ID was accepted: %v", err)
	}
	c, _ = recordingClient(t, "{"+batch+`,"unknown_field":1,"Unknown_Field":2}`)
	r, err := c.GetBatch(context.Background(), "batch_a")
	if err != nil || r.Data.ID != "batch_a" || !strings.Contains(string(r.Raw), "Unknown_Field") {
		t.Fatalf("unmodeled keys must stay in Raw: %v", err)
	}
	c, _ = recordingClient(t, `{"id":"a","ID":"b"}`)
	if _, err := c.RawRequest(context.Background(), http.MethodGet, "/v1/maps", nil, nil, nil); err != nil {
		t.Errorf("RawRequest has no typed fields to protect: %v", err)
	}
}

// TestRetrieveSuccessMustBeTrue: the contract allows success to be absent,
// and when it is present, its value is the constant true.
func TestRetrieveSuccessMustBeTrue(t *testing.T) {
	retrieve := func(body string) error {
		c, _ := recordingClient(t, body)
		_, err := c.Retrieve(context.Background(), RetrieveParams{RetrieveID: "r"})
		return err
	}
	for _, body := range []string{`{"markdown_content":"# A"}`, `{"markdown_content":"# A","success":true}`} {
		if err := retrieve(body); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, body := range []string{`{"success":false}`, `{"success":null}`, `{"success":"true"}`, `{"success":1}`, `{"Success":true}`, `{"success":true,"SUCCESS":false}`} {
		var decodeErr *DecodeError
		if err := retrieve(body); !errors.As(err, &decodeErr) || !errors.Is(err, errNotSuccessful) || decodeErr.Field != "success" {
			t.Errorf("%s: expected a DecodeError for success, got %v", body, err)
		}
	}
}

// TestScrapeResultReadsEachField: ScrapeResult reads each field of the
// result object, a null string as nil, and leaves unknown fields out. A
// result that is missing, null, or not an object, a string field of
// another JSON type, and a key that differs from a field name only in
// letter case give DecodeError.
func TestScrapeResultReadsEachField(t *testing.T) {
	full := `{"html_content":"<p>A</p>","markdown_content":"# A","text_content":"A","json_content":"{\"a\":1}",` +
		`"html_hosted_url":"https://h.example","markdown_hosted_url":"https://m.example","text_hosted_url":"https://t.example",` +
		`"json_hosted_url":"https://j.example","screenshot_hosted_url":"https://s.example",` +
		`"links_on_page":["https://example.com"],"page_metadata":{"title":"A"},"future_field":1}`
	result, err := Resource{Result: json.RawMessage(full)}.ScrapeResult()
	if err != nil {
		t.Fatal(err)
	}
	want := ScrapeResult{
		HTMLContent: Ptr("<p>A</p>"), MarkdownContent: Ptr("# A"), TextContent: Ptr("A"), JSONContent: Ptr(`{"a":1}`),
		HTMLHostedURL: Ptr("https://h.example"), MarkdownHostedURL: Ptr("https://m.example"), TextHostedURL: Ptr("https://t.example"),
		JSONHostedURL: Ptr("https://j.example"), ScreenshotHostedURL: Ptr("https://s.example"),
		LinksOnPage: json.RawMessage(`["https://example.com"]`), PageMetadata: json.RawMessage(`{"title":"A"}`),
	}
	if !reflect.DeepEqual(*result, want) {
		t.Errorf("got %+v, want %+v", *result, want)
	}
	result, err = Resource{Result: json.RawMessage(`{"markdown_content":null}`)}.ScrapeResult()
	if err != nil || result.MarkdownContent != nil || result.HTMLContent != nil {
		t.Errorf("null and absent fields: %+v (%v)", result, err)
	}
	for raw, cause := range map[string]error{
		"":      errNotJSONObject,
		"null":  errNotJSONObject,
		"[]":    errNotJSONObject,
		`"# A"`: errNotJSONObject,
		`{"markdown_content":"# A","Markdown_Content":"# B"}`: errAmbiguousField,
	} {
		_, err := Resource{Result: json.RawMessage(raw)}.ScrapeResult()
		var decodeErr *DecodeError
		if !errors.As(err, &decodeErr) || !errors.Is(err, cause) {
			t.Errorf("result %q: expected DecodeError with %v, got %v", raw, cause, err)
		}
	}
	for _, raw := range []string{`{"markdown_content":1}`, `{"text_content":{}}`, `{"screenshot_hosted_url":true}`, `{"html_content":["x"]}`} {
		_, err := Resource{Result: json.RawMessage(raw)}.ScrapeResult()
		var decodeErr *DecodeError
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &decodeErr) || !errors.As(err, &typeErr) {
			t.Errorf("result %s: expected DecodeError with a JSON type error, got %v", raw, err)
		}
	}
}

// TestTransportErrorChainHasNoURL: an error reporter can walk the wrapped
// errors. No error in the chain may show the request URL with its query.
func TestTransportErrorChainHasNoURL(t *testing.T) {
	const marker = "retrieve-marker-51c2"
	client, err := NewClient(Config{APIKey: "fixture-key", BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Retrieve(context.Background(), RetrieveParams{RetrieveID: marker})
	var transportErr *TransportError
	if !errors.As(err, &transportErr) {
		t.Fatalf("want TransportError, got %v", err)
	}
	for e := error(transportErr); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), marker) || strings.Contains(fmt.Sprintf("%+v", e), marker) {
			t.Fatalf("%T shows the query", e)
		}
	}

	// net/http quotes a malformed Location header in its error, also when
	// the client follows no redirects.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://[::1/?retrieve_id="+r.URL.Query().Get("retrieve_id"))
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	client, err = NewClient(Config{APIKey: "fixture-key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Retrieve(context.Background(), RetrieveParams{RetrieveID: marker})
	if !errors.As(err, &transportErr) {
		t.Fatalf("want TransportError for a malformed Location, got %v", err)
	}
	for e := error(transportErr); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), marker) || strings.Contains(fmt.Sprintf("%+v", e), marker) {
			t.Fatalf("%T shows the Location header", e)
		}
	}
}

// onlyTimeout reports a timeout through Timeout alone, without Temporary.
type onlyTimeout struct{}

func (onlyTimeout) Error() string { return "synthetic timeout" }
func (onlyTimeout) Timeout() bool { return true }

// TestCustomTransportErrorsAreSanitized: an error from a custom transport,
// also inside a *net.OpError, never reaches the error chain with its text.
// A timeout stays a timeout, also behind a wrapper that reports false.
func TestCustomTransportErrorsAreSanitized(t *testing.T) {
	const marker = "transport-marker-8d1e"
	failing := func(err error) *Client {
		return injectedClient(t, func(*http.Request) (*http.Response, error) { return nil, err })
	}
	inner := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("dial https://api.example/v1?q=" + marker)}
	_, err := failing(inner).GetBatch(context.Background(), "batch_x")
	var transportErr *TransportError
	if !errors.As(err, &transportErr) || !strings.Contains(err.Error(), "transport") {
		t.Fatalf("want TransportError, got %v", err)
	}
	for e := error(transportErr); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), marker) || strings.Contains(fmt.Sprintf("%+v", e), marker) {
			t.Fatalf("%T shows the text of the custom transport", e)
		}
	}
	if cause := errors.Unwrap(transportErr); cause == nil || cause.Error() != "olostep: connection failed" {
		t.Fatalf("the kind of failure is lost: %v", cause)
	}
	for name, cause := range map[string]error{
		"direct":       onlyTimeout{},
		"wrapped":      fmt.Errorf("custom transport: %w", onlyTimeout{}),
		"in a network": &net.OpError{Op: "read", Net: "tcp", Err: fmt.Errorf("wrapped: %w", onlyTimeout{})},
	} {
		if _, err := failing(cause).GetBatch(context.Background(), "batch_x"); !IsTimeout(err) {
			t.Errorf("%s timeout was not recognized: %v", name, err)
		}
	}
}
