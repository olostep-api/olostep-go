package olostep

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
)

type wireCase struct {
	ID          string `json:"id"`
	OperationID string `json:"operation_id"`
	Request     struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Query  [][2]string     `json:"query"`
		JSON   json.RawMessage `json:"json"`
	} `json:"request"`
	Response struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		JSON    json.RawMessage   `json:"json"`
	} `json:"response"`
}

// publicOperations lists every typed operation. The shared fixture file must
// have exactly one case for each.
var publicOperations = []string{
	"createScrape", "getScrape", "createBatch", "getBatch", "updateBatchMetadata", "listBatchItems", "cancelBatch",
	"createCrawl", "getCrawl", "listCrawlPages", "createMap", "getMap", "createAnswer", "getAnswer",
	"createSearch", "getSearch", "retrieve",
}

func loadWireCases(t *testing.T) map[string]wireCase {
	t.Helper()
	b, err := os.ReadFile("testdata/wire-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Cases []wireCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &suite); err != nil {
		t.Fatal(err)
	}
	cases := map[string]wireCase{}
	for _, fc := range suite.Cases {
		if _, duplicate := cases[fc.ID]; duplicate {
			t.Fatalf("duplicate fixture %s", fc.ID)
		}
		if fc.OperationID != fc.ID {
			t.Fatalf("fixture %s has operation_id %q", fc.ID, fc.OperationID)
		}
		cases[fc.ID] = fc
	}
	for _, id := range publicOperations {
		if _, ok := cases[id]; !ok {
			t.Fatalf("missing fixture for %s", id)
		}
	}
	if len(cases) != len(publicOperations) {
		t.Fatalf("expected %d fixtures, got %d", len(publicOperations), len(cases))
	}
	return cases
}

func checkResponse[T any](t *testing.T, r *APIResponse[T], want wireCase) {
	t.Helper()
	if r.StatusCode != want.Response.Status {
		t.Errorf("status: got %d, want %d", r.StatusCode, want.Response.Status)
	}
	for name, value := range want.Response.Headers {
		if got := r.Headers.Get(name); got != value {
			t.Errorf("header %s: got %q, want %q", name, got, value)
		}
	}
	if err := sameJSON(r.Raw, want.Response.JSON); err != nil {
		t.Errorf("raw response: %v", err)
	}
}

// serveWireCase answers one fixture request and reports any difference in
// the request. Header literals are spelled out here on purpose.
func serveWireCase(t *testing.T, fc wireCase, calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != fc.Request.Method || r.URL.EscapedPath() != fc.Request.Path {
			t.Errorf("method/path: %s %s", r.Method, r.URL.EscapedPath())
		}
		wantQuery := url.Values{}
		for _, pair := range fc.Request.Query {
			wantQuery.Add(pair[0], pair[1])
		}
		if r.URL.Query().Encode() != wantQuery.Encode() {
			t.Errorf("query mismatch: %s", r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("bearer auth missing")
		}
		if r.Header.Get("User-Agent") != "olostep-go/0.1.0" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("headers: %v", r.Header)
		}
		if hasBody := len(fc.Request.JSON) > 0; hasBody != (r.Header.Get("Content-Type") == "application/json") {
			t.Errorf("content type: %q", r.Header.Get("Content-Type"))
		}
		actual, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if err := sameJSON(actual, fc.Request.JSON); err != nil {
			t.Errorf("request body: %v", err)
		}
		for k, v := range fc.Response.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(fc.Response.Status)
		_, _ = w.Write(fc.Response.JSON)
	}
}

// operationCase calls one public operation with its fixture and checks the typed result.
type operationCase struct {
	call  func(*testing.T, context.Context, *Client, wireCase) (any, error)
	check func(*testing.T, any, wireCase)
}

// resourceCheck checks a Resource response with the given typed checks.
func resourceCheck(checks ...func(*testing.T, Resource)) func(*testing.T, any, wireCase) {
	return func(t *testing.T, result any, fc wireCase) {
		r := result.(*APIResponse[Resource])
		checkResponse(t, r, fc)
		for _, check := range checks {
			check(t, r.Data)
		}
	}
}

var operationCases = map[string]operationCase{
	"createScrape": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateScrape(ctx, mustDecode[ScrapeParams](t, fc.Request.JSON))
	}, resourceCheck(checkScrape)},
	"getScrape": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetScrape(ctx, "scrape_fixture")
	}, resourceCheck(checkScrape)},
	"createBatch": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateBatch(ctx, mustDecode[BatchParams](t, fc.Request.JSON))
	}, resourceCheck(checkBatch)},
	"getBatch": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetBatch(ctx, "batch_fixture")
	}, resourceCheck(checkBatch)},
	"updateBatchMetadata": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.UpdateBatch(ctx, "batch_fixture", mustDecode[BatchUpdateParams](t, fc.Request.JSON))
	}, resourceCheck(func(t *testing.T, r Resource) {
		expectEqual(t, "id", r.ID, "batch_fixture")
		if err := sameJSON(r.Metadata, []byte(`{"owner":"example"}`)); err != nil {
			t.Errorf("metadata: %v", err)
		}
	})},
	"listBatchItems": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.ListBatchItems(ctx, "batch_fixture", BatchItemsParams{Status: BatchItemCompleted, Cursor: Ptr(int64(0)), Limit: Ptr(int64(2))})
	}, func(t *testing.T, result any, fc wireCase) {
		r := result.(*APIResponse[BatchItemsPage])
		checkResponse(t, r, fc)
		expectEqual(t, "id", r.Data.ID, "batch_fixture")
		expectEqual(t, "status", r.Data.Status, StatusCompleted)
		if len(r.Data.Items) != 2 || r.Data.ItemsCount == nil || *r.Data.ItemsCount != 2 || r.Data.Cursor != nil {
			t.Fatalf("items: %+v", r.Data)
		}
		expectEqual(t, "first custom_id", r.Data.Items[0].CustomID, "item-1")
		expectEqual(t, "second custom_id", r.Data.Items[1].CustomID, "2")
		expectEqual(t, "retrieve_id", r.Data.Items[0].RetrieveID, "retrieve_fixture")
	}},
	"cancelBatch": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CancelBatch(ctx, "batch_fixture")
	}, func(t *testing.T, result any, fc wireCase) {
		r := result.(*APIResponse[BatchCancellation])
		checkResponse(t, r, fc)
		if r.Data != (BatchCancellation{TotalCount: 2, DoneCount: 1, InFlightCount: 0, CanceledCount: 1}) {
			t.Errorf("counts: %+v", r.Data)
		}
	}},
	"createCrawl": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateCrawl(ctx, mustDecode[CrawlParams](t, fc.Request.JSON))
	}, resourceCheck(checkCrawl)},
	"getCrawl": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetCrawl(ctx, "crawl_fixture")
	}, resourceCheck(checkCrawl)},
	"listCrawlPages": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.ListCrawlPages(ctx, "crawl_fixture", CrawlPagesParams{Cursor: Ptr(int64(0)), Limit: Ptr(int64(2)), Formats: []string{"html", "markdown"}})
	}, func(t *testing.T, result any, fc wireCase) {
		r := result.(*APIResponse[CrawlPagesPage])
		checkResponse(t, r, fc)
		expectEqual(t, "crawl_id", r.Data.CrawlID, "crawl_fixture")
		expectEqual(t, "pages_count", numberText(r.Data.PagesCount), "1")
		expectEqual(t, "cursor", numberText(r.Data.Cursor), "2.0")
		if len(r.Data.Pages) != 1 || r.Data.Pages[0].IsExternal == nil || *r.Data.Pages[0].IsExternal {
			t.Fatalf("pages: %+v", r.Data.Pages)
		}
		expectEqual(t, "page id", r.Data.Pages[0].ID, "page_fixture")
		expectEqual(t, "page retrieve_id", r.Data.Pages[0].RetrieveID, "retrieve_fixture")
	}},
	"createMap": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateMap(ctx, mustDecode[MapParams](t, fc.Request.JSON))
	}, resourceCheck(checkMap)},
	"getMap": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetMap(ctx, "map_fixture")
	}, resourceCheck(checkMap)},
	"createAnswer": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateAnswer(ctx, mustDecode[AnswerParams](t, fc.Request.JSON))
	}, resourceCheck(checkAnswer)},
	"getAnswer": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetAnswer(ctx, "answer_fixture")
	}, resourceCheck(checkAnswer)},
	"createSearch": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.CreateSearch(ctx, mustDecode[SearchParams](t, fc.Request.JSON))
	}, resourceCheck(checkSearch, func(t *testing.T, r Resource) {
		expectEqual(t, "credits_consumed", numberText(r.CreditsConsumed), "1.0")
	})},
	"getSearch": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.GetSearch(ctx, "search_fixture")
	}, resourceCheck(checkSearch)},
	"retrieve": {func(t *testing.T, ctx context.Context, c *Client, fc wireCase) (any, error) {
		return c.Retrieve(ctx, RetrieveParams{RetrieveID: "retrieve_fixture", Formats: []string{"html", "markdown"}})
	}, func(t *testing.T, result any, fc wireCase) {
		r := result.(*APIResponse[Content])
		checkResponse(t, r, fc)
		expectEqual(t, "html_content", textOf(r.Data.HTMLContent), "<h1>Example</h1>")
		expectEqual(t, "markdown_content", textOf(r.Data.MarkdownContent), "# Example")
	}},
}

func checkScrape(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "scrape_fixture")
	expectEqual(t, "object", r.Object, "scrape")
	expectEqual(t, "retrieve_id", r.RetrieveID, "retrieve_fixture")
	if r.CreditsConsumed != nil {
		t.Errorf("credits_consumed: got %s, want null", r.CreditsConsumed)
	}
	result, err := r.ScrapeResult()
	if err != nil || textOf(result.MarkdownContent) != "# Example Domain" || textOf(result.JSONContent) != `{"name":"Example"}` {
		t.Errorf("result: %s (%v)", r.Result, err)
	}
}

func checkBatch(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "batch_fixture")
	expectEqual(t, "status", r.Status, StatusInProgress)
	expectEqual(t, "total_urls", numberText(r.TotalURLs), "2")
	expectEqual(t, "completed_urls", numberText(r.CompletedURLs), "0")
}

func checkCrawl(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "crawl_fixture")
	expectEqual(t, "object", r.Object, "crawl")
	expectEqual(t, "status", r.Status, StatusInProgress)
}

func checkMap(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "map_fixture")
	if !reflect.DeepEqual(r.URLs, []string{"https://example.com"}) {
		t.Errorf("urls: %v", r.URLs)
	}
}

func checkAnswer(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "answer_fixture")
	expectEqual(t, "object", r.Object, "answer")
	if err := sameJSON(r.Result, []byte(`{"json_content":"{\"name\":\"Example\"}"}`)); err != nil {
		t.Errorf("result: %v", err)
	}
}

func checkSearch(t *testing.T, r Resource) {
	t.Helper()
	expectEqual(t, "id", r.ID, "search_fixture")
	result, err := r.SearchResult()
	if err != nil || result == nil || len(result.Links) != 1 {
		t.Fatalf("search links: %+v (%v)", result, err)
	}
	if err := sameJSON(result.Links[0], []byte(`{"url":"https://example.com","title":"Example Domain"}`)); err != nil {
		t.Errorf("link: %v", err)
	}
}

// TestAllPublicOperationsAgainstSharedFixtures sends each fixture over a
// loopback server, so that it checks the real HTTP encoding.
func TestAllPublicOperationsAgainstSharedFixtures(t *testing.T) {
	cases := loadWireCases(t)
	if len(operationCases) != len(publicOperations) {
		t.Fatalf("expected %d operation cases, got %d", len(publicOperations), len(operationCases))
	}
	for _, id := range publicOperations {
		fc := cases[id]
		op, ok := operationCases[id]
		if !ok {
			t.Fatalf("no operation case for %s", id)
		}
		t.Run(id, func(t *testing.T) {
			var calls atomic.Int32
			client, _ := loopbackClient(t, serveWireCase(t, fc, &calls))
			result, err := op.call(t, context.Background(), client, fc)
			if err != nil {
				t.Fatal(err)
			}
			op.check(t, result, fc)
			if calls.Load() != 1 {
				t.Fatalf("expected one request, got %d", calls.Load())
			}
		})
	}
}

// TestBatchStorageOnTheWire sends a batch with and without Storage over a
// loopback server. Storage goes out as "storage", and a nil Storage is left
// out. Each request must match the contract.
func TestBatchStorageOnTheWire(t *testing.T) {
	spec := loadSpec(t)
	base := loadWireCases(t)["createBatch"]
	for name, tc := range map[string]struct {
		storage *Storage
		wire    string
	}{
		"set":   {&Storage{ExpiresIn: "30d"}, `{"expires_in":"30d"}`},
		"unset": {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			fc := base
			params := mustDecode[BatchParams](t, fc.Request.JSON)
			params.Storage = tc.storage
			if tc.wire != "" {
				fc.Request.JSON = replaceJSON(t, fc.Request.JSON, "storage", tc.wire)
			}
			for _, problem := range fixtureProblems(spec, fc) {
				t.Errorf("contract: %s", problem)
			}
			var calls atomic.Int32
			client, _ := loopbackClient(t, serveWireCase(t, fc, &calls))
			response, err := client.CreateBatch(context.Background(), params)
			if err != nil {
				t.Fatal(err)
			}
			checkResponse(t, response, fc)
			expectEqual(t, "requests", calls.Load(), int32(1))
		})
	}
}

// TestCallerHeadersAreCanonicalized: a caller header with a lowercase key,
// such as "content-type" or "accept", is replaced by the client's value,
// so exactly one header of each reaches the wire.
func TestCallerHeadersAreCanonicalized(t *testing.T) {
	var seen http.Header
	client, _ := loopbackClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		_, _ = io.WriteString(w, "{}")
	})
	headers := http.Header{"content-type": {"text/plain"}, "accept": {"text/html"}, "x-trace-id": {"abc"}}
	if _, err := client.RawRequest(context.Background(), http.MethodPost, "/v1/maps", nil, map[string]string{"url": "https://example.com"}, headers); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"Content-Type": "application/json", "Accept": "application/json", "X-Trace-Id": "abc"} {
		if got := seen.Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("%s on the wire: %q, want exactly [%q]", name, got, want)
		}
	}
}
