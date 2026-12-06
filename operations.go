package olostep

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	apiPrefix          = "/v1/"
	scrapesCollection  = "scrapes"
	batchesCollection  = "batches"
	crawlsCollection   = "crawls"
	mapsCollection     = "maps"
	answersCollection  = "answers"
	searchesCollection = "searches"
	retrievePath       = apiPrefix + "retrieve"
	itemsSuffix        = "/items"
	pagesSuffix        = "/pages"
	cancelSuffix       = "/cancel"
)

// Query parameter names. Validation messages use the same names.
const (
	queryStatus      = "status"
	queryCursor      = "cursor"
	queryLimit       = "limit"
	querySearchQuery = "search_query"
	queryFormats     = "formats"
	queryRetrieveID  = "retrieve_id"
)

// Batch item statuses that ListBatchItems can filter by.
const (
	BatchItemCompleted = "completed"
	BatchItemFailed    = "failed"
)

// Limits that the API contract states.
const (
	maxMetadataKeyLength   = 40
	maxMetadataValueLength = 500
	countryCodeLength      = 2
)

// Fields that the live API contract requires in each successful response,
// with their JSON types. A typed operation returns DecodeError when one is
// missing, null, or of another type.
var (
	scrapeFields = []field{{"id", kindString}, {"object", kindString}, {"created", kindInteger},
		{"url", kindString}, {"retrieve_id", kindString}, {"result", kindObject}}
	batchFields = []field{{"id", kindString}, {"object", kindString}, {"status", kindString},
		{"created", kindNumber}, {"total_urls", kindInteger}, {"completed_urls", kindInteger}}
	batchItemsFields = []field{{"id", kindString}, {"object", kindString}, {"status", kindString},
		{"items", kindArray}, {"items_count", kindInteger}}
	batchCancellationFields = []field{{"total_count", kindCount}, {"done_count", kindCount},
		{"in_flight_count", kindCount}, {"canceled_count", kindCount}}
	crawlFields = []field{{"id", kindString}, {"object", kindString}, {"status", kindString},
		{"created", kindNumber}, {"start_url", kindString}}
	crawlPagesFields = []field{{"object", kindString}, {"status", kindString}, {"pages_count", kindNumber},
		{"pages", kindArray}}
	mapFields    = []field{{"id", kindString}, {"urls_count", kindInteger}, {"urls", kindArray}}
	answerFields = []field{{"id", kindString}, {"object", kindString}, {"created", kindNumber}, {"task", kindString}}
	searchFields = []field{{"id", kindString}, {"created", kindNumber}, {"query", kindString}}
)

// CreateScrape scrapes one URL.
func (c *Client) CreateScrape(ctx context.Context, p ScrapeParams) (*APIResponse[Resource], error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + scrapesCollection, body: p, required: scrapeFields})
}

func (p ScrapeParams) validate() error {
	if err := checkURL("url_to_scrape", p.URLToScrape); err != nil {
		return err
	}
	if err := checkRange("wait_before_scraping", p.WaitBeforeScraping, 0, maxSafeInteger); err != nil {
		return err
	}
	if err := checkCountry(p.Country); err != nil {
		return err
	}
	if err := checkActions(p.Actions); err != nil {
		return err
	}
	if err := checkJSONKind("screenshot", p.Screenshot, true); err != nil {
		return err
	}
	return checkJSONKind("screen_size", p.ScreenSize, false)
}

// checkActions requires each action to be a JSON object with a string
// "type", as the API contract does.
func checkActions(actions []json.RawMessage) error {
	for _, action := range actions {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(action, &object); err != nil || object == nil {
			return invalid("each action must be a JSON object with a string type")
		}
		if kind := bytes.TrimSpace(object["type"]); len(kind) == 0 || kind[0] != '"' {
			return invalid("each action must be a JSON object with a string type")
		}
	}
	return nil
}

// checkJSONKind requires a raw JSON value, when it is set, to be a JSON
// object, or also a JSON boolean when allowBool is true.
func checkJSONKind(name string, raw json.RawMessage, allowBool bool) error {
	if len(raw) == 0 {
		return nil
	}
	// Only the outer kind matters, so nested numbers are never converted.
	if value := bytes.TrimSpace(raw); json.Valid(value) {
		switch value[0] {
		case '{':
			return nil
		case 't', 'f':
			if allowBool {
				return nil
			}
		}
	}
	if allowBool {
		return invalid(name + " must be a JSON boolean or object")
	}
	return invalid(name + " must be a JSON object")
}

// GetScrape reads a scrape by its ID.
func (c *Client) GetScrape(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, scrapesCollection, id, scrapeFields)
}

// CreateBatch starts a batch of URLs. It returns when the API accepted the
// batch; use WaitForBatch to wait for the result.
func (c *Client) CreateBatch(ctx context.Context, p BatchParams) (*APIResponse[Resource], error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + batchesCollection, body: p, required: batchFields})
}

func (p BatchParams) validate() error {
	if len(p.Items) == 0 {
		return invalid("items must not be empty")
	}
	for _, item := range p.Items {
		if err := item.validate(); err != nil {
			return err
		}
	}
	if p.Webhook != nil {
		if err := checkURL("webhook url", p.Webhook.URL); err != nil {
			return err
		}
	}
	if err := checkCountry(p.Country); err != nil {
		return err
	}
	return checkMetadata(p.Metadata)
}

func (item BatchInputItem) validate() error {
	if err := checkURL("each item url", item.URL); err != nil {
		return err
	}
	if err := item.CustomID.validate(); err != nil {
		return err
	}
	return checkMetadata(item.Metadata)
}

// GetBatch reads a batch by its ID.
func (c *Client) GetBatch(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, batchesCollection, id, batchFields)
}

// UpdateBatch changes the metadata of a batch.
func (c *Client) UpdateBatch(ctx context.Context, id string, p BatchUpdateParams) (*APIResponse[Resource], error) {
	if p.Metadata == nil {
		return nil, invalid("metadata must be an object; use an empty string to delete a key")
	}
	if err := checkMetadata(p.Metadata); err != nil {
		return nil, err
	}
	path, err := resourcePath(batchesCollection, id)
	if err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPatch, path: path, body: p, required: batchFields})
}

// CancelBatch cancels the queued items of a batch. Items that are already
// running can still finish. It sends POST /v1/batches/{id}/cancel without a
// body, at most once. The API contract says that a second cancellation is
// safe.
func (c *Client) CancelBatch(ctx context.Context, id string) (*APIResponse[BatchCancellation], error) {
	path, err := resourcePath(batchesCollection, id)
	if err != nil {
		return nil, err
	}
	return request[BatchCancellation](ctx, c, call{method: http.MethodPost, path: path + cancelSuffix, required: batchCancellationFields})
}

// ListBatchItems reads one page of the finished items of a batch.
func (c *Client) ListBatchItems(ctx context.Context, id string, p BatchItemsParams) (*APIResponse[BatchItemsPage], error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	path, err := resourcePath(batchesCollection, id)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if p.Status != "" {
		q.Set(queryStatus, p.Status)
	}
	setInt(q, queryCursor, p.Cursor)
	setInt(q, queryLimit, p.Limit)
	return request[BatchItemsPage](ctx, c, call{method: http.MethodGet, path: path + itemsSuffix, query: q, required: batchItemsFields})
}

func (p BatchItemsParams) validate() error {
	switch p.Status {
	case "", BatchItemCompleted, BatchItemFailed:
	default:
		return invalid(fmt.Sprintf("%s must be %q, %q, or empty", queryStatus, BatchItemCompleted, BatchItemFailed))
	}
	if err := checkRange(queryCursor, p.Cursor, -maxSafeInteger, maxSafeInteger); err != nil {
		return err
	}
	return checkRange(queryLimit, p.Limit, -maxSafeInteger, maxSafeInteger)
}

// CreateCrawl starts a crawl. It returns when the API accepted the crawl;
// use WaitForCrawl to wait for the result.
func (c *Client) CreateCrawl(ctx context.Context, p CrawlParams) (*APIResponse[Resource], error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + crawlsCollection, body: p, required: crawlFields})
}

func (p CrawlParams) validate() error {
	if err := checkURL("start_url", p.StartURL); err != nil {
		return err
	}
	if p.Webhook != "" {
		if err := checkURL("webhook", p.Webhook); err != nil {
			return err
		}
	}
	positive := []struct {
		name  string
		value *int64
	}{{"max_pages", p.MaxPages}, {"max_depth", p.MaxDepth}, {"top_n", p.TopN}, {"timeout", p.Timeout}}
	for _, field := range positive {
		if err := checkRange(field.name, field.value, 1, maxSafeInteger); err != nil {
			return err
		}
	}
	return nil
}

// GetCrawl reads a crawl by its ID.
func (c *Client) GetCrawl(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, crawlsCollection, id, crawlFields)
}

// ListCrawlPages reads one page of the pages that a crawl finished.
func (c *Client) ListCrawlPages(ctx context.Context, id string, p CrawlPagesParams) (*APIResponse[CrawlPagesPage], error) {
	if err := checkRange(queryCursor, p.Cursor, -maxSafeInteger, maxSafeInteger); err != nil {
		return nil, err
	}
	if err := checkRange(queryLimit, p.Limit, -maxSafeInteger, maxSafeInteger); err != nil {
		return nil, err
	}
	path, err := resourcePath(crawlsCollection, id)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	setInt(q, queryCursor, p.Cursor)
	setInt(q, queryLimit, p.Limit)
	if p.SearchQuery != "" {
		q.Set(querySearchQuery, p.SearchQuery)
	}
	for _, format := range p.Formats {
		q.Add(queryFormats, format)
	}
	return request[CrawlPagesPage](ctx, c, call{method: http.MethodGet, path: path + pagesSuffix, query: q, required: crawlPagesFields})
}

// CreateMap lists the URLs of a website.
func (c *Client) CreateMap(ctx context.Context, p MapParams) (*APIResponse[Resource], error) {
	if err := checkURL("url", p.URL); err != nil {
		return nil, err
	}
	if err := checkRange("top_n", p.TopN, 1, maxSafeInteger); err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + mapsCollection, body: p, required: mapFields})
}

// GetMap reads a map by its ID.
func (c *Client) GetMap(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, mapsCollection, id, mapFields)
}

// CreateAnswer asks the API to research and answer a task.
func (c *Client) CreateAnswer(ctx context.Context, p AnswerParams) (*APIResponse[Resource], error) {
	if p.Task == "" {
		return nil, invalid("task is required")
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + answersCollection, body: p, required: answerFields})
}

// GetAnswer reads an answer by its ID.
func (c *Client) GetAnswer(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, answersCollection, id, answerFields)
}

// Retrieve reads stored content by its retrieve ID.
func (c *Client) Retrieve(ctx context.Context, p RetrieveParams) (*APIResponse[Content], error) {
	if p.RetrieveID == "" {
		return nil, invalid(queryRetrieveID + " is required")
	}
	q := url.Values{queryRetrieveID: {p.RetrieveID}}
	for _, format := range p.Formats {
		q.Add(queryFormats, format)
	}
	return request[Content](ctx, c, call{method: http.MethodGet, path: retrievePath, query: q})
}

func setInt(q url.Values, name string, value *int64) {
	if value != nil {
		q.Set(name, strconv.FormatInt(*value, 10))
	}
}

func checkRange(name string, value *int64, minimum, maximum int64) error {
	if value == nil || (*value >= minimum && *value <= maximum) {
		return nil
	}
	return invalid(fmt.Sprintf("%s must be from %d to %d", name, minimum, maximum))
}

// uriSymbols are the characters other than letters, digits, and % that
// RFC 3986 allows in a URI.
const uriSymbols = "-._~:/?#[]@!$&'()*+,;="

// checkURL requires an absolute http or https URL, with the scheme in any
// letter case. It checks the original string, which the client sends
// unchanged: only URI characters, valid percent-encoding, and a host after
// "//".
func checkURL(name, value string) error {
	if value == "" {
		return invalid(name + " is required; use an absolute URL that starts with https://")
	}
	u, err := url.Parse(value)
	valid := err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
		isURIText(value) && validBracketedHost(u)
	if !valid {
		return invalid(name + " must be an absolute URL that starts with https:// (or http://), such as https://example.com, with spaces and other special characters percent-encoded")
	}
	return nil
}

// validBracketedHost requires an IPv6 address inside brackets, as RFC 3986
// does. Some Go versions accept a name there, such as https://[example.com]/.
func validBracketedHost(u *url.URL) bool {
	if !strings.HasPrefix(u.Host, "[") {
		return true
	}
	address, _, _ := strings.Cut(u.Hostname(), "%")
	return strings.Contains(address, ":") && net.ParseIP(address) != nil
}

// isURIText reports whether s has only URI characters and valid percent-encoding.
func isURIText(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte(uriSymbols, c) >= 0:
		case c == '%' && i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]):
			i += 2
		default:
			return false
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// checkCountry requires a two-letter country code when one is set.
func checkCountry(country string) error {
	if country != "" && utf8.RuneCountInString(country) != countryCodeLength {
		return invalid("country must be a two-letter ISO 3166-1 code")
	}
	return nil
}

// checkMetadata applies the metadata limits of the API contract: keys of
// at most 40 characters and values of at most 500 characters.
func checkMetadata(metadata map[string]string) error {
	for key, value := range metadata {
		if utf8.RuneCountInString(key) > maxMetadataKeyLength {
			return invalid(fmt.Sprintf("metadata keys can have at most %d characters", maxMetadataKeyLength))
		}
		if utf8.RuneCountInString(value) > maxMetadataValueLength {
			return invalid(fmt.Sprintf("metadata values can have at most %d characters", maxMetadataValueLength))
		}
	}
	return nil
}
