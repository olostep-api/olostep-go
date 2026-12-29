package olostep

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestDec27IdempotencyKeyAndMetadataSerialization(t *testing.T) {
	var gotBody []byte
	var gotKey string
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		gotKey = r.Header.Get(headerIdempotencyKey)
		gotBody, _ = io.ReadAll(r.Body)
		return jsonResponse(r, http.StatusOK, `{"id":"x","object":"x","created":1,"url":"u","retrieve_id":"r","result":{},"status":"in_progress","total_urls":1,"completed_urls":0,"start_url":"u","urls_count":0,"urls":[],"task":"t","query":"q"}`), nil
	})
	ctx := context.Background()

	if _, err := c.CreateScrape(ctx, ScrapeParams{
		URLToScrape:    "https://example.com",
		Parser:         &Parser{Auto: Ptr(true)},
		Metadata:       Metadata(map[string]any{"env": "prod", "attempt": 2, "dry_run": false}),
		IdempotencyKey: "key-scrape-1",
	}); err != nil {
		t.Fatalf("CreateScrape: %v", err)
	}
	expectEqual(t, "scrape idempotency header", gotKey, "key-scrape-1")
	if err := sameJSON(gotBody, []byte(`{"url_to_scrape":"https://example.com","parser":{"auto":true},"metadata":{"attempt":2,"dry_run":false,"env":"prod"}}`)); err != nil {
		t.Errorf("scrape body: %v", err)
	}

	if _, err := c.CreateMap(ctx, MapParams{
		URL:            "https://example.com",
		Metadata:       ClearMetadata(),
		IdempotencyKey: "key-map-1",
	}); err != nil {
		t.Fatalf("CreateMap: %v", err)
	}
	expectEqual(t, "map idempotency header", gotKey, "key-map-1")
	if err := sameJSON(gotBody, []byte(`{"url":"https://example.com","metadata":null}`)); err != nil {
		t.Errorf("map body: %v", err)
	}

	if _, err := c.CreateAnswer(ctx, AnswerParams{
		Task:           "summarize",
		Metadata:       ClearMetadataEmpty(),
		IdempotencyKey: "key-answer-1",
	}); err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	expectEqual(t, "answer idempotency header", gotKey, "key-answer-1")
	if err := sameJSON(gotBody, []byte(`{"task":"summarize","metadata":""}`)); err != nil {
		t.Errorf("answer body: %v", err)
	}

	if _, err := c.CreateSearch(ctx, SearchParams{
		Query:          "olostep",
		Metadata:       Metadata(map[string]any{"team": "sdk"}),
		IdempotencyKey: "key-search-1",
	}); err != nil {
		t.Fatalf("CreateSearch: %v", err)
	}
	expectEqual(t, "search idempotency header", gotKey, "key-search-1")
	if err := sameJSON(gotBody, []byte(`{"query":"olostep","metadata":{"team":"sdk"}}`)); err != nil {
		t.Errorf("search body: %v", err)
	}
}

func TestDec27BatchAndCrawlWebhookUnions(t *testing.T) {
	var gotBody []byte
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		gotBody, _ = io.ReadAll(r.Body)
		return jsonResponse(r, http.StatusOK, `{"id":"x","object":"x","status":"in_progress","created":1,"total_urls":1,"completed_urls":0,"start_url":"u"}`), nil
	})
	ctx := context.Background()

	if _, err := c.CreateBatch(ctx, BatchParams{
		Items: []BatchInputItem{{
			URL:     "https://example.com",
			Country: "US",
			State:   "CA",
			City:    "San Francisco",
		}},
		CompletionWindow: "2h",
		Webhook:          WebhookByID("webhook_abc123"),
		IdempotencyKey:   "key-batch-1",
	}); err != nil {
		t.Fatalf("CreateBatch with webhook ID: %v", err)
	}
	if err := sameJSON(gotBody, []byte(`{"items":[{"url":"https://example.com","country":"US","state":"CA","city":"San Francisco"}],"webhook":{"id":"webhook_abc123"},"completion_window":"2h"}`)); err != nil {
		t.Errorf("batch webhook ID body: %v", err)
	}

	if _, err := c.CreateBatch(ctx, BatchParams{
		Items:   []BatchInputItem{{URL: "https://example.com"}},
		Webhook: DisableWebhook(),
	}); err != nil {
		t.Fatalf("CreateBatch with disabled webhook: %v", err)
	}
	if err := sameJSON(gotBody, []byte(`{"items":[{"url":"https://example.com"}],"webhook":false}`)); err != nil {
		t.Errorf("batch disabled webhook body: %v", err)
	}

	crawlCases := []struct {
		name string
		hook *CrawlWebhook
		want string
	}{
		{"url", CrawlWebhookURL("https://hooks.example.com/u"), `{"start_url":"https://example.com","webhook":"https://hooks.example.com/u"}`},
		{"id", CrawlWebhookByID("webhook_c1"), `{"start_url":"https://example.com","webhook":{"id":"webhook_c1"}}`},
		{"endpoint", CrawlWebhookEndpoint("https://hooks.example.com/e"), `{"start_url":"https://example.com","webhook":{"endpoint":"https://hooks.example.com/e"}}`},
		{"events", CrawlWebhookWithEvents("https://hooks.example.com/c", WebhookCrawlCompleted), `{"start_url":"https://example.com","webhook":{"url":"https://hooks.example.com/c","events":["crawl.completed"]}}`},
		{"disabled", DisableCrawlWebhook(), `{"start_url":"https://example.com","webhook":false}`},
		{"default", DefaultCrawlWebhook(), `{"start_url":"https://example.com","webhook":""}`},
		{"null", NullCrawlWebhook(), `{"start_url":"https://example.com","webhook":null}`},
	}
	for _, tc := range crawlCases {
		if _, err := c.CreateCrawl(ctx, CrawlParams{
			StartURL:      "https://example.com",
			WebhookConfig: tc.hook,
		}); err != nil {
			t.Fatalf("CreateCrawl %s: %v", tc.name, err)
		}
		if err := sameJSON(gotBody, []byte(tc.want)); err != nil {
			t.Errorf("CreateCrawl %s: %v", tc.name, err)
		}
	}
}

func TestDec27CrawlPagesTopLevelURLsAndValidation(t *testing.T) {
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		return jsonResponse(r, http.StatusOK, `{"crawl_id":"crawl_1","object":"crawl","status":"completed","pages_count":1,"pages":[{"id":"p1","retrieve_id":"r1","url":"https://example.com"}],"external_urls":["https://other.example"],"failed_urls":["https://bad.example"]}`), nil
	})
	resp, err := c.ListCrawlPages(context.Background(), "crawl_1", CrawlPagesParams{})
	if err != nil {
		t.Fatalf("ListCrawlPages: %v", err)
	}
	if len(resp.Data.ExternalURLs) != 1 || resp.Data.ExternalURLs[0] != "https://other.example" {
		t.Errorf("ExternalURLs = %v", resp.Data.ExternalURLs)
	}
	if len(resp.Data.FailedURLs) != 1 || resp.Data.FailedURLs[0] != "https://bad.example" {
		t.Errorf("FailedURLs = %v", resp.Data.FailedURLs)
	}

	refusing := refusingClient(t)
	ctx := context.Background()
	expectValidation(t, "blank idempotency key", func() error {
		_, err := refusing.CreateScrape(ctx, ScrapeParams{URLToScrape: "https://example.com", IdempotencyKey: "   "})
		return err
	}())
	expectValidation(t, "CRLF idempotency key", func() error {
		_, err := refusing.CreateScrape(ctx, ScrapeParams{URLToScrape: "https://example.com", IdempotencyKey: "a\r\nX-Evil: 1"})
		return err
	}())
	if err := Metadata(map[string]any{"k": nil, "n": 1, "b": true}).validate(true); err != nil {
		t.Errorf("MetadataUpdate.validate(true) refused valid update map: %v", err)
	}
	expectValidation(t, "bracket metadata key", func() error {
		_, err := refusing.CreateScrape(ctx, ScrapeParams{URLToScrape: "https://example.com", Metadata: Metadata(map[string]any{"bad[0]": "v"})})
		return err
	}())
	expectValidation(t, "null metadata value on create", func() error {
		_, err := refusing.CreateScrape(ctx, ScrapeParams{URLToScrape: "https://example.com", Metadata: Metadata(map[string]any{"k": nil})})
		return err
	}())
	expectValidation(t, "invalid completion_window", func() error {
		_, err := refusing.CreateBatch(ctx, BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}, CompletionWindow: "99h"})
		return err
	}())
	expectValidation(t, "invalid webhook id", func() error {
		_, err := refusing.CreateBatch(ctx, BatchParams{Items: []BatchInputItem{{URL: "https://example.com"}}, Webhook: WebhookByID("not_a_webhook")})
		return err
	}())
	expectValidation(t, "both crawl webhook and webhook_config", func() error {
		_, err := refusing.CreateCrawl(ctx, CrawlParams{StartURL: "https://example.com", Webhook: "https://hooks.example.com", WebhookConfig: DisableCrawlWebhook()})
		return err
	}())

	var decoded Webhook
	if err := json.Unmarshal([]byte(`false`), &decoded); err != nil || !decoded.Disabled {
		t.Errorf("unmarshal false webhook: %+v, %v", decoded, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"webhook_42"}`), &decoded); err != nil || decoded.ID != "webhook_42" {
		t.Errorf("unmarshal id webhook: %+v, %v", decoded, err)
	}
	if err := json.Unmarshal([]byte(`null`), &decoded); err != nil || decoded.Disabled || decoded.ID != "" || decoded.URL != "" {
		t.Errorf("unmarshal null webhook: %+v, %v", decoded, err)
	}

	// JSON round trips for SearchParams metadata and CrawlParams webhook unions.
	for _, tc := range []struct {
		name string
		in   SearchParams
		want string
	}{
		{"map", SearchParams{Query: "q", Metadata: Metadata(map[string]any{"team": "sdk", "n": 2})}, `{"query":"q","metadata":{"n":2,"team":"sdk"}}`},
		{"empty string", SearchParams{Query: "q", Metadata: ClearMetadataEmpty()}, `{"query":"q","metadata":""}`},
	} {
		raw, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatalf("marshal SearchParams %s: %v", tc.name, err)
		}
		var out SearchParams
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal SearchParams %s: %v", tc.name, err)
		}
		remarshaled, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("remarshal SearchParams %s: %v", tc.name, err)
		}
		if err := sameJSON(remarshaled, []byte(tc.want)); err != nil {
			t.Errorf("round-trip SearchParams %s: %v", tc.name, err)
		}
	}
	for _, tc := range []struct {
		name string
		in   CrawlParams
		want string
	}{
		{"webhook id", CrawlParams{StartURL: "https://example.com", WebhookConfig: CrawlWebhookByID("webhook_1")}, `{"start_url":"https://example.com","webhook":{"id":"webhook_1"}}`},
		{"webhook disabled", CrawlParams{StartURL: "https://example.com", WebhookConfig: DisableCrawlWebhook()}, `{"start_url":"https://example.com","webhook":false}`},
		{"webhook string", CrawlParams{StartURL: "https://example.com", Webhook: "https://hooks.example.com/c"}, `{"start_url":"https://example.com","webhook":"https://hooks.example.com/c"}`},
	} {
		raw, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatalf("marshal CrawlParams %s: %v", tc.name, err)
		}
		var out CrawlParams
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal CrawlParams %s: %v", tc.name, err)
		}
		remarshaled, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("remarshal CrawlParams %s: %v", tc.name, err)
		}
		if err := sameJSON(remarshaled, []byte(tc.want)); err != nil {
			t.Errorf("round-trip CrawlParams %s: %v", tc.name, err)
		}
	}
}
