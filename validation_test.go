package olostep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestConfigurationAndEscapeHatchValidation(t *testing.T) {
	for _, base := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com/?", "https://example.com/#", "https://example.com/v1", "ftp://example.com"} {
		if _, err := NewClient(Config{APIKey: "x", BaseURL: base}); err == nil {
			t.Errorf("accepted unsafe base %s", base)
		}
	}
	c := refusingClient(t)
	for _, path := range []string{"https://elsewhere.example/x", "//elsewhere.example/x", "/a/../x", "/%2e%2e/x", "/%252e%252e/x", "/a\\b", "/x?y=z"} {
		if _, err := c.RawRequest(context.Background(), http.MethodGet, path, nil, nil, nil); err == nil {
			t.Errorf("accepted unsafe path %s", path)
		}
	}
	for _, header := range []string{"aUtHoRiZaTiOn", "Proxy-Authorization", "Host"} {
		if _, err := c.RawRequest(context.Background(), http.MethodGet, "/v1/maps", nil, nil, http.Header{header: []string{"x"}}); err == nil {
			t.Fatal("allowed reserved header override")
		}
	}
	if _, err := c.RawRequest(context.Background(), "TRACE", "/v1/maps", nil, nil, nil); err == nil {
		t.Fatal("allowed an unsupported method")
	}
}

// TestResourceIDsThatChangeThePathAreRefused covers every typed method that
// puts an ID in the path.
func TestResourceIDsThatChangeThePathAreRefused(t *testing.T) {
	c := refusingClient(t)
	ctx := context.Background()
	byID := map[string]func(string) error{
		"GetScrape": func(id string) error { _, err := c.GetScrape(ctx, id); return err },
		"GetBatch":  func(id string) error { _, err := c.GetBatch(ctx, id); return err },
		"UpdateBatch": func(id string) error {
			_, err := c.UpdateBatch(ctx, id, BatchUpdateParams{Metadata: map[string]string{}})
			return err
		},
		"ListBatchItems": func(id string) error { _, err := c.ListBatchItems(ctx, id, BatchItemsParams{}); return err },
		"CancelBatch":    func(id string) error { _, err := c.CancelBatch(ctx, id); return err },
		"GetCrawl":       func(id string) error { _, err := c.GetCrawl(ctx, id); return err },
		"ListCrawlPages": func(id string) error { _, err := c.ListCrawlPages(ctx, id, CrawlPagesParams{}); return err },
		"GetMap":         func(id string) error { _, err := c.GetMap(ctx, id); return err },
		"GetAnswer":      func(id string) error { _, err := c.GetAnswer(ctx, id); return err },
		"GetSearch":      func(id string) error { _, err := c.GetSearch(ctx, id); return err },
		"WaitForBatch": func(id string) error {
			_, err := c.WaitForBatch(ctx, id, WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
			return err
		},
	}
	ids := []string{"", ".", "..", "a/b", "/", "batch_x/../crawls", "a\\b", "a?b", "a#b", "a%b", "a%2Fb", "a;b", "a\nb", "a\x00b", "a\x7fb"}
	for name, send := range byID {
		for _, id := range ids {
			expectValidation(t, fmt.Sprintf("%s(%q)", name, id), send(id))
		}
	}
}

func TestAllowedIDsAreEscapedIntoOneSegment(t *testing.T) {
	t.Setenv(APIKeyEnvironmentVariable, "environment-key")
	for id, want := range map[string]string{
		"batch_abc123":  "/v1/scrapes/batch_abc123",
		"id with space": "/v1/scrapes/id%20with%20space",
		"a.b-c~d":       "/v1/scrapes/a.b-c~d",
		"é":             "/v1/scrapes/%C3%A9",
	} {
		c, err := NewClient(Config{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.EscapedPath() != want {
				t.Errorf("ID %q sent as %s", id, r.URL.EscapedPath())
			}
			if r.Header.Get("Authorization") != "Bearer environment-key" {
				t.Error("environment fallback missing")
			}
			return jsonResponse(r, http.StatusOK, `{"id":"x","object":"scrape","created":1,"url":"u","retrieve_id":"r","result":{}}`), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetScrape(context.Background(), id); err != nil {
			t.Errorf("ID %q: %v", id, err)
		}
	}
}

func TestRequestValidationStopsBeforeTransport(t *testing.T) {
	c := refusingClient(t)
	ctx := context.Background()
	item := BatchInputItem{URL: "https://example.com"}
	longKey := map[string]string{strings.Repeat("k", maxMetadataKeyLength+1): "value"}
	longValue := map[string]string{"key": strings.Repeat("v", maxMetadataValueLength+1)}
	tooBig := Ptr(int64(maxSafeInteger + 1))
	batch := func(p BatchParams) func() error {
		return func() error { _, err := c.CreateBatch(ctx, p); return err }
	}
	scrape := func(p ScrapeParams) func() error {
		return func() error { _, err := c.CreateScrape(ctx, p); return err }
	}
	crawl := func(p CrawlParams) func() error {
		return func() error { _, err := c.CreateCrawl(ctx, p); return err }
	}
	calls := map[string]func() error{
		"empty batch":              batch(BatchParams{}),
		"item without url":         batch(BatchParams{Items: []BatchInputItem{{CustomID: StringCustomID("a")}}}),
		"item url not a URL":       batch(BatchParams{Items: []BatchInputItem{{URL: "not a URL"}}}),
		"item url without scheme":  batch(BatchParams{Items: []BatchInputItem{{URL: "example.com"}}}),
		"empty string custom_id":   batch(BatchParams{Items: []BatchInputItem{{URL: "https://example.com", CustomID: StringCustomID("")}}}),
		"webhook not a URL":        batch(BatchParams{Items: []BatchInputItem{item}, Webhook: &Webhook{URL: "hooks"}}),
		"webhook object no URL":    batch(BatchParams{Items: []BatchInputItem{item}, Webhook: &Webhook{Events: []string{WebhookBatchCompleted}}}),
		"batch country too long":   batch(BatchParams{Items: []BatchInputItem{item}, Country: "USA"}),
		"long metadata value":      batch(BatchParams{Items: []BatchInputItem{{URL: "https://example.com", Metadata: longValue}}}),
		"scrape without url":       scrape(ScrapeParams{}),
		"scrape url not a URL":     scrape(ScrapeParams{URLToScrape: "not a URL"}),
		"scrape url without host":  scrape(ScrapeParams{URLToScrape: "https://"}),
		"scrape negative wait":     scrape(ScrapeParams{URLToScrape: "https://example.com", WaitBeforeScraping: Ptr(int64(-1))}),
		"scrape wait too big":      scrape(ScrapeParams{URLToScrape: "https://example.com", WaitBeforeScraping: tooBig}),
		"scrape country too short": scrape(ScrapeParams{URLToScrape: "https://example.com", Country: "u"}),
		"crawl without url":        crawl(CrawlParams{}),
		"crawl url not a URL":      crawl(CrawlParams{StartURL: "not a URL"}),
		"crawl max pages zero":     crawl(CrawlParams{StartURL: "https://example.com", MaxPages: Ptr(int64(0))}),
		"crawl max pages too big":  crawl(CrawlParams{StartURL: "https://example.com", MaxPages: tooBig}),
		"crawl max depth zero":     crawl(CrawlParams{StartURL: "https://example.com", MaxDepth: Ptr(int64(0))}),
		"crawl top_n too big":      crawl(CrawlParams{StartURL: "https://example.com", TopN: tooBig}),
		"crawl timeout zero":       crawl(CrawlParams{StartURL: "https://example.com", Timeout: Ptr(int64(0))}),
		"crawl timeout too big":    crawl(CrawlParams{StartURL: "https://example.com", Timeout: tooBig}),
		"long metadata key": func() error {
			_, err := c.UpdateBatch(ctx, "batch_x", BatchUpdateParams{Metadata: longKey})
			return err
		},
		"nil update metadata": func() error { _, err := c.UpdateBatch(ctx, "batch_x", BatchUpdateParams{}); return err },
		"unknown item status": func() error {
			_, err := c.ListBatchItems(ctx, "batch_x", BatchItemsParams{Status: "pending"})
			return err
		},
		"items limit too big": func() error {
			_, err := c.ListBatchItems(ctx, "batch_x", BatchItemsParams{Limit: tooBig})
			return err
		},
		"items limit too small": func() error {
			_, err := c.ListBatchItems(ctx, "batch_x", BatchItemsParams{Limit: Ptr(int64(-maxSafeInteger - 1))})
			return err
		},
		"items cursor too big": func() error {
			_, err := c.ListBatchItems(ctx, "batch_x", BatchItemsParams{Cursor: tooBig})
			return err
		},
		"pages limit too big": func() error {
			_, err := c.ListCrawlPages(ctx, "crawl_x", CrawlPagesParams{Limit: tooBig})
			return err
		},
		"pages cursor too small": func() error {
			_, err := c.ListCrawlPages(ctx, "crawl_x", CrawlPagesParams{Cursor: Ptr(int64(-maxSafeInteger - 1))})
			return err
		},
		"map without url":   func() error { _, err := c.CreateMap(ctx, MapParams{}); return err },
		"map url not a URL": func() error { _, err := c.CreateMap(ctx, MapParams{URL: "example.com"}); return err },
		"map top_n zero": func() error {
			_, err := c.CreateMap(ctx, MapParams{URL: "https://example.com", TopN: Ptr(int64(0))})
			return err
		},
		"answer without task": func() error { _, err := c.CreateAnswer(ctx, AnswerParams{}); return err },
		"retrieve without id": func() error { _, err := c.Retrieve(ctx, RetrieveParams{}); return err },
	}
	for name, call := range calls {
		expectValidation(t, name, call())
	}
}

// TestURLFieldsAreStrict: a URL field takes only an absolute http or https
// URL, exactly as it is sent, with a message that asks for https://.
func TestURLFieldsAreStrict(t *testing.T) {
	c := refusingClient(t)
	ctx := context.Background()
	for _, value := range []string{
		"example.com", "www.example.com/page", "//example.com", "https:/example.com", "https://", "ftp://example.com",
		"mailto:team@example.com", "FTP://example.com", "https://example.com/a b",
		"https://example.com/?q=a b", "https://example.com/#a b", " https://example.com", "https://example.com/\t",
		"https://exämple.com", "https://example.com/ä", "https://example.com/%zz", "https://example.com/?q=%z",
		"https://example.com/?q=%", "https://example.com/<script>", "https://example.com/\"q\"", "https://example.com\\path",
	} {
		_, err := c.CreateScrape(ctx, ScrapeParams{URLToScrape: value})
		expectValidation(t, value, err)
		if err != nil && !strings.Contains(err.Error(), "https://") {
			t.Errorf("%q: the message does not ask for https://: %v", value, err)
		}
		for name, send := range map[string]func() error{
			"batch item": func() error {
				_, err := c.CreateBatch(ctx, BatchParams{Items: []BatchInputItem{{URL: value}}})
				return err
			},
			"batch webhook": func() error {
				_, err := c.CreateBatch(ctx, BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}, Webhook: &Webhook{URL: value}})
				return err
			},
			"crawl": func() error { _, err := c.CreateCrawl(ctx, CrawlParams{StartURL: value}); return err },
			"map":   func() error { _, err := c.CreateMap(ctx, MapParams{URL: value}); return err },
		} {
			expectValidation(t, name+" "+value, send())
		}
	}
	var sent []string
	ok := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		var body struct {
			URL string `json:"url_to_scrape"`
		}
		payload, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(payload, &body); err != nil {
			t.Error(err)
		}
		sent = append(sent, body.URL)
		return jsonResponse(r, http.StatusOK, `{"id":"x","object":"scrape","created":1,"url":"u","retrieve_id":"r","result":{}}`), nil
	})
	valid := []string{
		"https://example.com", "http://example.com/", "https://example.com/a%20b?q=1&r=%2F#top",
		"https://user:pass@example.com:8443/path;v=1", "https://[2001:db8::1]/", "https://EXAMPLE.com/Path",
		"HTTPS://example.com", "Https://Example.com/A%2fb", "HTTP://example.com/",
	}
	for _, value := range valid {
		if _, err := ok.CreateScrape(ctx, ScrapeParams{URLToScrape: value}); err != nil {
			t.Errorf("%q refused: %v", value, err)
		}
	}
	if !reflect.DeepEqual(sent, valid) {
		t.Errorf("URLs were not sent exactly: %q", sent)
	}
}

// TestRangesFollowTheSpec: the client checks only the limits that the
// contract states. The page limits take the whole range of the contract,
// and metadata has no key-count limit.
func TestRangesFollowTheSpec(t *testing.T) {
	c, rec := recordingClient(t, `{"id":"b","object":"batch","status":"in_progress","created":1,"total_urls":1,"completed_urls":0,"items":[],"items_count":0,"pages_count":0,"pages":[]}`)
	ctx := context.Background()
	for _, limit := range []int64{10_001, 0, -1, maxSafeInteger, -maxSafeInteger} {
		if _, err := c.ListBatchItems(ctx, "batch_x", BatchItemsParams{Limit: Ptr(limit)}); err != nil {
			t.Errorf("batch items limit %d: %v", limit, err)
		}
		if _, err := c.ListCrawlPages(ctx, "crawl_x", CrawlPagesParams{Limit: Ptr(limit)}); err != nil {
			t.Errorf("crawl pages limit %d: %v", limit, err)
		}
	}
	if got := rec.query("limit"); got[0] != "10001" || got[2] != "0" {
		t.Errorf("limits sent: %v", got)
	}
	many := map[string]string{}
	for i := 0; i < 51; i++ {
		many[fmt.Sprintf("key-%d", i)] = "value"
	}
	if _, err := c.UpdateBatch(ctx, "batch_x", BatchUpdateParams{Metadata: many}); err != nil {
		t.Errorf("51 metadata keys: %v", err)
	}
}

// TestNumberCustomIDRule: the contract gives the number form of custom_id
// no range, so any JSON number is accepted, from NumberCustomID or JSON.
func TestNumberCustomIDRule(t *testing.T) {
	for _, text := range []string{"1.5", "0", "-9007199254740991", "9007199254740992", "1e30", "-1e30", "1e-300"} {
		var id CustomID
		if err := id.UnmarshalJSON([]byte(text)); err != nil || id.validate() != nil || id.String() != text || !id.IsNumber() {
			t.Errorf("custom_id %s refused: %v", text, err)
		}
	}
	for _, text := range []string{"true", "{}", "[1]", "01", "1."} {
		var id CustomID
		if err := id.UnmarshalJSON([]byte(text)); err == nil {
			t.Errorf("custom_id %s accepted", text)
		}
	}
	for _, id := range []*CustomID{NumberCustomID(maxSafeInteger + 1), NumberCustomID(-1 << 63), StringCustomID("a")} {
		if err := id.validate(); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	expectValidation(t, "empty string", StringCustomID("").validate())
	var body []byte
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		body, _ = io.ReadAll(r.Body)
		return jsonResponse(r, http.StatusOK, `{"id":"b","object":"batch","status":"in_progress","created":1,"total_urls":1,"completed_urls":0}`), nil
	})
	if _, err := c.CreateBatch(context.Background(), BatchParams{Items: []BatchInputItem{{URL: "https://example.com", CustomID: NumberCustomID(maxSafeInteger + 1)}}}); err != nil {
		t.Fatal(err)
	}
	if err := sameJSON(body, []byte(`{"items":[{"custom_id":9007199254740992,"url":"https://example.com"}]}`)); err != nil {
		t.Error(err)
	}
}

// TestSpecRequestForms sends each form that the live contract accepts for
// fields with more than one form, and the boundary values of the ranges.
func TestSpecRequestForms(t *testing.T) {
	var body []byte
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		return jsonResponse(r, http.StatusOK, `{"id":"x","object":"x","created":1,"url":"u","retrieve_id":"r","result":{},"status":"s","total_urls":1,"completed_urls":0,"start_url":"u","urls_count":0,"urls":[],"task":"t","query":"q"}`), nil
	})
	ctx := context.Background()
	url := "https://example.com"
	scrape := func(p ScrapeParams) func() error {
		return func() error { p.URLToScrape = url; _, err := c.CreateScrape(ctx, p); return err }
	}
	batch := func(p BatchParams) func() error {
		return func() error { _, err := c.CreateBatch(ctx, p); return err }
	}
	cases := []struct {
		name string
		send func() error
		want string
	}{
		{"batch item without custom_id", batch(BatchParams{Items: []BatchInputItem{{URL: url}}}), `{"items":[{"url":"https://example.com"}]}`},
		{"string and number custom_id", batch(BatchParams{Items: []BatchInputItem{{URL: url, CustomID: StringCustomID("a")}, {URL: url, CustomID: NumberCustomID(-maxSafeInteger)}}}),
			`{"items":[{"custom_id":"a","url":"https://example.com"},{"custom_id":-9007199254740991,"url":"https://example.com"}]}`},
		{"webhook string", batch(BatchParams{Items: []BatchInputItem{{URL: url}}, Webhook: &Webhook{URL: "https://hooks.example.com"}}),
			`{"items":[{"url":"https://example.com"}],"webhook":"https://hooks.example.com"}`},
		{"webhook object", batch(BatchParams{Items: []BatchInputItem{{URL: url}}, Webhook: &Webhook{URL: "https://hooks.example.com", Events: []string{WebhookBatchCompleted, WebhookBatchProgress}}}),
			`{"items":[{"url":"https://example.com"}],"webhook":{"url":"https://hooks.example.com","events":["batch.completed","batch.progress"]}}`},
		{"webhook object without events", batch(BatchParams{Items: []BatchInputItem{{URL: url}}, Webhook: &Webhook{URL: "https://hooks.example.com", Events: []string{}}}),
			`{"items":[{"url":"https://example.com"}],"webhook":{"url":"https://hooks.example.com","events":[]}}`},
		{"selector list", scrape(ScrapeParams{RemoveCSSSelectors: CSSSelectorList("nav", ".ads")}), `{"url_to_scrape":"https://example.com","remove_css_selectors":["nav",".ads"]}`},
		{"empty selector list", scrape(ScrapeParams{RemoveCSSSelectors: CSSSelectorList()}), `{"url_to_scrape":"https://example.com","remove_css_selectors":[]}`},
		{"default selectors", scrape(ScrapeParams{RemoveCSSSelectors: DefaultCSSSelectors()}), `{"url_to_scrape":"https://example.com","remove_css_selectors":"default"}`},
		{"no selectors", scrape(ScrapeParams{RemoveCSSSelectors: NoCSSSelectors()}), `{"url_to_scrape":"https://example.com","remove_css_selectors":"none"}`},
		{"screenshot boolean", scrape(ScrapeParams{Screenshot: []byte("true")}), `{"url_to_scrape":"https://example.com","screenshot":true}`},
		{"wait boundaries", scrape(ScrapeParams{WaitBeforeScraping: Ptr(int64(maxSafeInteger))}), `{"url_to_scrape":"https://example.com","wait_before_scraping":9007199254740991}`},
		{"empty storage", scrape(ScrapeParams{Storage: &Storage{}}), `{"url_to_scrape":"https://example.com","storage":{}}`},
		{"answer string json_format", func() error {
			_, err := c.CreateAnswer(ctx, AnswerParams{Task: "t", JSONFormat: []byte(`"a list of names"`)})
			return err
		}, `{"task":"t","json_format":"a list of names"}`},
		{"crawl without max_pages", func() error {
			_, err := c.CreateCrawl(ctx, CrawlParams{StartURL: url, Timeout: Ptr(int64(30))})
			return err
		}, `{"start_url":"https://example.com","timeout":30}`},
		{"crawl max_pages maximum", func() error {
			_, err := c.CreateCrawl(ctx, CrawlParams{StartURL: url, MaxPages: Ptr(int64(maxSafeInteger))})
			return err
		}, `{"start_url":"https://example.com","max_pages":9007199254740991}`},
	}
	for _, tc := range cases {
		body = nil
		if err := tc.send(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := sameJSON(body, []byte(tc.want)); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestRequestFormsDecode(t *testing.T) {
	params := mustDecode[BatchParams](t, []byte(`{"items":[{"url":"u","custom_id":"a"},{"url":"u","custom_id":7},{"url":"u","custom_id":null}],"webhook":{"url":"w","events":[]}}`))
	if params.Items[0].CustomID.String() != "a" || params.Items[1].CustomID.String() != "7" || !params.Items[1].CustomID.IsNumber() {
		t.Errorf("custom IDs: %+v", params.Items)
	}
	if params.Webhook == nil || params.Webhook.URL != "w" || params.Webhook.Events == nil {
		t.Errorf("webhook: %+v", params.Webhook)
	}
	if hook := mustDecode[Webhook](t, []byte(`"w"`)); hook.URL != "w" || hook.Events != nil {
		t.Errorf("webhook string: %+v", hook)
	}
	for _, text := range []string{`"default"`, `"none"`, `["a"]`} {
		selectors := mustDecode[CSSSelectors](t, []byte(text))
		if err := sameJSON(must(selectors.MarshalJSON()), []byte(text)); err != nil {
			t.Errorf("selectors %s: %v", text, err)
		}
	}
	var selectors CSSSelectors
	if err := selectors.UnmarshalJSON([]byte(`"other"`)); err == nil {
		t.Error("unknown selector mode accepted")
	}
	var id CustomID
	for _, text := range []string{`true`, `{}`, `[1]`} {
		if err := id.UnmarshalJSON([]byte(text)); err == nil {
			t.Errorf("custom_id %s accepted", text)
		}
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestZeroValueClient(t *testing.T) {
	var c Client
	c.Close()
	var missing *Client
	missing.Close()
	_, err := c.GetBatch(context.Background(), "batch_x")
	expectValidation(t, "zero-value client", err)
}

// TestCancelBatch sends one bodyless POST to the typed route and keeps a
// 409 conflict as an APIError.
func TestCancelBatch(t *testing.T) {
	var requests []string
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		payload, _ := io.ReadAll(r.Body)
		requests = append(requests, r.Method+" "+r.URL.EscapedPath()+" "+string(payload)+" "+r.Header.Get("Content-Type"))
		return jsonResponse(r, http.StatusConflict, `{"object":"error","id":"e","code":"conflict","type":"conflict","status":409,"title":"Conflict","metadata":{}}`), nil
	})
	_, err := c.CancelBatch(context.Background(), "batch_x")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected a 409 APIError, got %v", err)
	}
	if !reflect.DeepEqual(requests, []string{"POST /v1/batches/batch_x/cancel  "}) {
		t.Fatalf("requests: %q", requests)
	}
}

// TestTypedNilTransportIsRefused: a nil pointer or a nil function in the
// Transport interface would panic on first use, so NewClient refuses it.
func TestTypedNilTransportIsRefused(t *testing.T) {
	var transport *http.Transport
	var function roundTripFunc
	for name, rt := range map[string]http.RoundTripper{"nil *http.Transport": transport, "nil function": function} {
		client, err := NewClient(Config{APIKey: "x", Transport: rt})
		expectValidation(t, name, err)
		if client != nil {
			t.Errorf("%s: a client was returned", name)
		}
	}
}

// TestScopedIPv6OriginStaysIntact: the zone of a scoped IPv6 address keeps
// its escaping in the origin, so requests can be built.
func TestScopedIPv6OriginStaysIntact(t *testing.T) {
	var host string
	c, err := NewClient(Config{APIKey: "x", BaseURL: "https://[fe80::1%25eth0]:8443", Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		host = r.URL.Host
		return jsonResponse(r, http.StatusOK, "{}"), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RawRequest(context.Background(), http.MethodGet, "/v1/maps", nil, nil, nil); err != nil {
		t.Fatalf("request with a scoped IPv6 origin: %v", err)
	}
	expectEqual(t, "host", host, "[fe80::1%eth0]:8443")
	expectEqual(t, "config", fmt.Sprintf("%v", Config{BaseURL: "https://[fe80::1%25eth0]:8443"}), "olostep.Config{APIKey: BaseURL:https://[fe80::1%25eth0]:8443 Timeout:0s MaxResponseBytes:0}")
}

// TestCrawlWebhookAndBracketedHostsAreChecked: a nonempty crawl webhook gets
// the URL check, and a host in brackets must be an IPv6 address on every
// Go version. Refused values make no request.
func TestCrawlWebhookAndBracketedHostsAreChecked(t *testing.T) {
	c := refusingClient(t)
	ctx := context.Background()
	for _, hook := range []string{"ftp://hooks.example.com/crawl", "hooks.example.com/crawl", "https://hooks.example.com/a b", "https://[example.com]/"} {
		_, err := c.CreateCrawl(ctx, CrawlParams{StartURL: "https://example.com", Webhook: hook})
		expectValidation(t, "crawl webhook "+hook, err)
	}
	for _, value := range []string{"https://[example.com]/", "https://[127.0.0.1]/", "http://[]/", "https://[v1.fe]/", "https://[::1"} {
		_, err := c.CreateScrape(ctx, ScrapeParams{URLToScrape: value})
		expectValidation(t, value, err)
	}
	accepting, rec := recordingClient(t, `{"id":"x","object":"x","status":"in_progress","created":1,"start_url":"u","url":"u","retrieve_id":"r","result":{}}`)
	if _, err := accepting.CreateCrawl(ctx, CrawlParams{StartURL: "https://example.com", Webhook: "https://hooks.example.com/crawl"}); err != nil {
		t.Errorf("valid crawl webhook: %v", err)
	}
	for _, value := range []string{"https://[::1]:8443/", "https://[2001:db8::1]/", "https://[fe80::1%25eth0]/"} {
		if _, err := accepting.CreateScrape(ctx, ScrapeParams{URLToScrape: value}); err != nil {
			t.Errorf("%s refused: %v", value, err)
		}
	}
	expectEqual(t, "requests", rec.count(), 4)
}

// TestRawPathsRefuseControlCharacters: a control character in a raw path,
// also percent-encoded once or twice, is refused before any request.
func TestRawPathsRefuseControlCharacters(t *testing.T) {
	c := refusingClient(t)
	for _, path := range []string{"/v1/maps%00", "/v1/maps%7f", "/v1/maps%7F", "/v1/%0d%0aX-Injected:1", "/v1/maps%2500", "/v1/maps\x00", "/v1/maps\x7f", "/v1/maps%1b"} {
		_, err := c.RawRequest(context.Background(), http.MethodGet, path, nil, nil, nil)
		expectValidation(t, path, err)
	}
}

// TestAPIKeyRefusesWhitespaceAndControlCharacters: a key with whitespace
// or a control character anywhere is refused, from Config and from the
// environment.
func TestAPIKeyRefusesWhitespaceAndControlCharacters(t *testing.T) {
	for _, key := range []string{"a b", "a\tb", " key", "key\n", "a\x00b", "a\x7fb", "a\u00a0b", "a\u2028b", "a\u0085b"} {
		_, err := NewClient(Config{APIKey: key})
		expectValidation(t, fmt.Sprintf("key %q", key), err)
		if strings.ContainsRune(key, 0) {
			continue // an environment variable cannot hold a NUL byte
		}
		t.Setenv(APIKeyEnvironmentVariable, key)
		_, err = NewClient(Config{})
		expectValidation(t, fmt.Sprintf("environment key %q", key), err)
	}
	if _, err := NewClient(Config{APIKey: "ol_live-Key.123_abc"}); err != nil {
		t.Errorf("a plain key was refused: %v", err)
	}
}

// TestScrapeRawJSONShapes: raw JSON fields must have the JSON kind of the
// contract.
func TestScrapeRawJSONShapes(t *testing.T) {
	scrape := func(change func(*ScrapeParams)) ScrapeParams {
		p := ScrapeParams{URLToScrape: "https://example.com"}
		change(&p)
		return p
	}
	refused := map[string]ScrapeParams{
		"action without type": scrape(func(p *ScrapeParams) { p.Actions = []json.RawMessage{json.RawMessage(`{}`)} }),
		"action type number":  scrape(func(p *ScrapeParams) { p.Actions = []json.RawMessage{json.RawMessage(`{"type":1}`)} }),
		"action type case":    scrape(func(p *ScrapeParams) { p.Actions = []json.RawMessage{json.RawMessage(`{"Type":"wait"}`)} }),
		"null action":         scrape(func(p *ScrapeParams) { p.Actions = []json.RawMessage{json.RawMessage(`null`)} }),
		"screenshot string":   scrape(func(p *ScrapeParams) { p.Screenshot = json.RawMessage(`"bad"`) }),
		"screenshot null":     scrape(func(p *ScrapeParams) { p.Screenshot = json.RawMessage(`null`) }),
		"screen size boolean": scrape(func(p *ScrapeParams) { p.ScreenSize = json.RawMessage(`true`) }),
	}
	for name, p := range refused {
		expectValidation(t, name, p.validate())
	}
	accepted := scrape(func(p *ScrapeParams) {
		p.Actions = []json.RawMessage{json.RawMessage(`{"type":"wait","milliseconds":1}`)}
		p.Screenshot = json.RawMessage(`true`)
		p.ScreenSize = json.RawMessage(`{"width":800}`)
	})
	if err := accepted.validate(); err != nil {
		t.Fatalf("valid raw JSON fields were refused: %v", err)
	}
	if err := scrape(func(p *ScrapeParams) { p.Screenshot = json.RawMessage(`{"full_page":true,"future_option":1e309}`) }).validate(); err != nil {
		t.Fatalf("a screenshot object was refused: %v", err)
	}
	expectValidation(t, "invalid JSON", scrape(func(p *ScrapeParams) { p.ScreenSize = json.RawMessage(`{"width":}`) }).validate())
}
