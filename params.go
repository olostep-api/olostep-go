package olostep

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
)

// Ptr returns a pointer to value. Use it to send optional zero and false
// values, which a nil pointer would omit.
func Ptr[T any](value T) *T { return &value }

// Storage sets how long the API keeps the stored result. The OpenAPI
// contract lists it for batches. For scrapes and the other operations, it
// follows the Olostep API reference.
type Storage struct {
	// ExpiresIn is a retention period such as "30d" or "never". Empty leaves
	// the API default.
	ExpiresIn string `json:"expires_in,omitempty"`
}

// Parser selects a parser by its ID or enables automatic parser selection.
type Parser struct {
	// ID is the parser ID.
	ID string `json:"id,omitempty"`
	// Auto selects a built-in parser matching the URL when ID is omitted.
	Auto *bool `json:"auto,omitempty"`
}

// LLMExtract asks for structured data, described by a JSON schema or a prompt.
type LLMExtract struct {
	// Schema is a JSON schema that describes the data to extract.
	Schema json.RawMessage `json:"schema,omitempty"`
	// Prompt describes the data to extract in natural language.
	Prompt string `json:"prompt,omitempty"`
}

// LinksOnPage filters and orders the links found on a page.
type LinksOnPage struct {
	// IncludeLinks lists the links to keep.
	IncludeLinks []string `json:"include_links,omitempty"`
	// ExcludeLinks lists the links to leave out.
	ExcludeLinks []string `json:"exclude_links,omitempty"`
	// QueryToOrderLinksBy orders the links by how well they match this text.
	QueryToOrderLinksBy string `json:"query_to_order_links_by,omitempty"`
}

// CSS selector modes of the remove_css_selectors field.
const (
	cssSelectorsDefault = "default"
	cssSelectorsNone    = "none"
)

// CSSSelectors is the remove_css_selectors value of a scrape: the API's
// default list, no selectors, or your own list. Create it with
// DefaultCSSSelectors, NoCSSSelectors, or CSSSelectorList.
type CSSSelectors struct {
	mode      string
	selectors []string
}

// DefaultCSSSelectors removes the API's default list of selectors. It is sent as "default".
func DefaultCSSSelectors() *CSSSelectors { return &CSSSelectors{mode: cssSelectorsDefault} }

// NoCSSSelectors removes nothing. It is sent as "none".
func NoCSSSelectors() *CSSSelectors { return &CSSSelectors{mode: cssSelectorsNone} }

// CSSSelectorList removes the elements that match these selectors. It is
// sent as a JSON array, also when the list is empty.
func CSSSelectorList(selectors ...string) *CSSSelectors {
	return &CSSSelectors{selectors: append([]string{}, selectors...)}
}

// MarshalJSON writes "default", "none", or an array of selectors.
func (s CSSSelectors) MarshalJSON() ([]byte, error) {
	if s.mode != "" {
		return json.Marshal(s.mode)
	}
	if s.selectors == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(s.selectors)
}

// UnmarshalJSON reads "default", "none", or an array of selectors.
func (s *CSSSelectors) UnmarshalJSON(data []byte) error {
	var mode string
	if err := json.Unmarshal(data, &mode); err == nil {
		if mode != cssSelectorsDefault && mode != cssSelectorsNone {
			return errors.New("remove_css_selectors must be \"default\", \"none\", or a list")
		}
		*s = CSSSelectors{mode: mode}
		return nil
	}
	var selectors []string
	if err := json.Unmarshal(data, &selectors); err != nil {
		return err
	}
	*s = *CSSSelectorList(selectors...)
	return nil
}

// ScrapeParams are the inputs of CreateScrape. Objects without a typed model,
// such as actions and screenshot settings, are raw JSON; RawRequest can send
// fields that this type does not model.
type ScrapeParams struct {
	// URLToScrape is the page to scrape: an absolute http or https URL, such
	// as https://example.com, with spaces and other special characters
	// percent-encoded. The client sends it exactly as given.
	URLToScrape string `json:"url_to_scrape"`
	// Formats are the output formats, such as "markdown" or "html". Empty
	// leaves the API default.
	Formats []string `json:"formats,omitempty"`
	// WaitBeforeScraping is the time to wait before the scrape, in
	// milliseconds, from 0 to 2^53-1.
	WaitBeforeScraping *int64 `json:"wait_before_scraping,omitempty"`
	// Country is the two-letter ISO 3166-1 code of the country to scrape from.
	Country string `json:"country,omitempty"`
	// RemoveCSSSelectors selects the elements to remove from the page.
	RemoveCSSSelectors *CSSSelectors `json:"remove_css_selectors,omitempty"`
	// Transformer selects how the API transforms the HTML.
	Transformer string `json:"transformer,omitempty"`
	// RemoveImages removes images from the content.
	RemoveImages *bool `json:"remove_images,omitempty"`
	// RemoveClassNames lists the CSS class names to remove.
	RemoveClassNames []string `json:"remove_class_names,omitempty"`
	// Actions are browser actions, each a JSON object with a "type" field.
	Actions []json.RawMessage `json:"actions,omitempty"`
	// Parser extracts structured data with a parser.
	Parser *Parser `json:"parser,omitempty"`
	// LLMExtract extracts structured data with a language model.
	LLMExtract *LLMExtract `json:"llm_extract,omitempty"`
	// LinksOnPage filters and orders the links of the page.
	LinksOnPage *LinksOnPage `json:"links_on_page,omitempty"`
	// ScreenSize is a JSON object with the browser screen settings.
	ScreenSize json.RawMessage `json:"screen_size,omitempty"`
	// Screenshot is true, false, or a JSON object with screenshot settings.
	Screenshot json.RawMessage `json:"screenshot,omitempty"`
	// Storage sets how long the API keeps the result, such as "30d". It
	// follows the Olostep API reference; the OpenAPI contract does not list it.
	Storage *Storage `json:"storage,omitempty"`
	// Metadata attaches key-value metadata to the scrape.
	Metadata *MetadataUpdate `json:"metadata,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// CustomID is your identifier for a batch item in a request. The API
// accepts a nonempty string or a JSON number. Create one with
// StringCustomID or NumberCustomID. The API always returns it as a string,
// in BatchItem.CustomID.
type CustomID struct {
	text     string
	isNumber bool
}

// StringCustomID is a custom ID sent as a JSON string. It must not be empty.
func StringCustomID(id string) *CustomID { return &CustomID{text: id} }

// NumberCustomID is a custom ID sent as a JSON number.
func NumberCustomID(id int64) *CustomID {
	return &CustomID{text: strconv.FormatInt(id, 10), isNumber: true}
}

// String returns the ID as text. A number keeps the digits that the API sent.
func (c CustomID) String() string { return c.text }

// IsNumber reports whether the ID is a JSON number.
func (c CustomID) IsNumber() bool { return c.isNumber }

// MarshalJSON writes the ID as a JSON string or a JSON number.
func (c CustomID) MarshalJSON() ([]byte, error) {
	if c.isNumber {
		return []byte(c.text), nil
	}
	return json.Marshal(c.text)
}

// UnmarshalJSON reads a JSON string, a JSON number, or null.
func (c *CustomID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*c = CustomID{}
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*c = CustomID{text: text}
		return nil
	}
	number := json.Number(bytes.TrimSpace(data))
	if !isNumberLiteral(data) {
		return errors.New("custom_id must be a string or a JSON number")
	}
	*c = CustomID{text: number.String(), isNumber: true}
	return nil
}

// validate applies the rule of the API contract: a nonempty string, or a
// JSON number without a range limit.
func (c *CustomID) validate() error {
	if c == nil {
		return nil
	}
	if !c.isNumber && c.text == "" {
		return invalid("custom_id must be a nonempty string or a number")
	}
	if c.isNumber && !isNumberLiteral([]byte(c.text)) {
		return invalid("a number custom_id must be a JSON number")
	}
	return nil
}

// BatchInputItem is one URL of a batch.
type BatchInputItem struct {
	// CustomID is your identifier for the item, unique within the batch.
	// Nil lets the API assign one.
	CustomID *CustomID `json:"custom_id,omitempty"`
	// URL is the page to scrape: an absolute http or https URL, sent exactly as given.
	URL string `json:"url"`
	// Metadata are your key-value pairs for the item.
	Metadata map[string]string `json:"metadata,omitempty"`
	// ScreenSize is a JSON object with the browser screen settings for this item.
	ScreenSize json.RawMessage `json:"screen_size,omitempty"`
	// Country is the two-letter ISO 3166-1 country code for this item.
	Country string `json:"country,omitempty"`
	// State is the optional state or region name for this item.
	State string `json:"state,omitempty"`
	// City is the optional city name for this item.
	City string `json:"city,omitempty"`
}

// Batch webhook events.
const (
	WebhookBatchCompleted = "batch.completed"
	WebhookBatchProgress  = "batch.progress"
)

// Crawl webhook events.
const (
	WebhookCrawlCompleted = "crawl.completed"
)

// Webhook is the webhook of a batch. With Disabled true it is sent as false.
// With ID set it is sent as {"id": ...}. Otherwise, with nil Events it is sent
// as the URL string, and with non-nil Events as {"url": ..., "events": ...}.
type Webhook struct {
	// URL receives the webhook calls: an absolute http or https URL.
	URL string
	// Events are the events to send, such as WebhookBatchCompleted.
	Events []string
	// ID references a team webhook subscription (webhook_...).
	ID string
	// Disabled suppresses webhook delivery when true (serialized as false).
	Disabled bool
}

// WebhookByID references an existing webhook subscription by ID.
func WebhookByID(id string) *Webhook { return &Webhook{ID: id} }

// DisableWebhook suppresses webhook delivery for this batch (sent as false).
func DisableWebhook() *Webhook { return &Webhook{Disabled: true} }

// webhookObject is the object form of a batch webhook.
type webhookObject struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

// webhookIDObject is the subscription-ID form of a webhook.
type webhookIDObject struct {
	ID string `json:"id"`
}

// MarshalJSON writes false, {"id": ...}, the URL string, or {"url", "events"}.
func (w Webhook) MarshalJSON() ([]byte, error) {
	if w.Disabled {
		return []byte("false"), nil
	}
	if w.ID != "" {
		return json.Marshal(webhookIDObject{ID: w.ID})
	}
	if w.Events == nil {
		return json.Marshal(w.URL)
	}
	return json.Marshal(webhookObject{URL: w.URL, Events: w.Events})
}

// UnmarshalJSON reads null, false, a URL string, {"id": ...}, or {"url", "events"}.
func (w *Webhook) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*w = Webhook{}
		return nil
	}
	var flag bool
	if err := json.Unmarshal(trimmed, &flag); err == nil {
		if flag {
			return errors.New("webhook boolean must be false")
		}
		*w = Webhook{Disabled: true}
		return nil
	}
	var address string
	if err := json.Unmarshal(trimmed, &address); err == nil {
		*w = Webhook{URL: address}
		return nil
	}
	var object struct {
		ID     string   `json:"id"`
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return err
	}
	if object.ID != "" {
		*w = Webhook{ID: object.ID}
		return nil
	}
	if object.Events == nil {
		object.Events = []string{}
	}
	*w = Webhook{URL: object.URL, Events: object.Events}
	return nil
}

// CrawlWebhook models the expanded 7-branch webhook union on CreateCrawl.
type CrawlWebhook struct {
	mode     string
	url      string
	endpoint string
	id       string
	events   []string
}

const (
	crawlWebhookModeURL      = "url"
	crawlWebhookModeEndpoint = "endpoint"
	crawlWebhookModeID       = "id"
	crawlWebhookModeEvents   = "events"
	crawlWebhookModeDisabled = "disabled"
	crawlWebhookModeDefault  = "default"
	crawlWebhookModeNull     = "null"
)

// CrawlWebhookURL sends a webhook URL string.
func CrawlWebhookURL(address string) *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeURL, url: address}
}

// CrawlWebhookEndpoint sends {"endpoint": address}.
func CrawlWebhookEndpoint(endpoint string) *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeEndpoint, endpoint: endpoint}
}

// CrawlWebhookByID sends {"id": id}.
func CrawlWebhookByID(id string) *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeID, id: id}
}

// CrawlWebhookWithEvents sends {"url": address, "events": events}.
func CrawlWebhookWithEvents(address string, events ...string) *CrawlWebhook {
	copied := make([]string, len(events))
	copy(copied, events)
	return &CrawlWebhook{mode: crawlWebhookModeEvents, url: address, events: copied}
}

// DisableCrawlWebhook suppresses webhook delivery by sending false.
func DisableCrawlWebhook() *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeDisabled}
}

// DefaultCrawlWebhook sends "" to use team defaults.
func DefaultCrawlWebhook() *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeDefault}
}

// NullCrawlWebhook sends null to use team defaults.
func NullCrawlWebhook() *CrawlWebhook {
	return &CrawlWebhook{mode: crawlWebhookModeNull}
}

// MarshalJSON encodes the selected crawl webhook union branch.
func (w CrawlWebhook) MarshalJSON() ([]byte, error) {
	switch w.mode {
	case crawlWebhookModeURL:
		return json.Marshal(w.url)
	case crawlWebhookModeEndpoint:
		return json.Marshal(struct {
			Endpoint string `json:"endpoint"`
		}{Endpoint: w.endpoint})
	case crawlWebhookModeID:
		return json.Marshal(webhookIDObject{ID: w.id})
	case crawlWebhookModeEvents:
		events := w.events
		if events == nil {
			events = []string{}
		}
		return json.Marshal(webhookObject{URL: w.url, Events: events})
	case crawlWebhookModeDisabled:
		return []byte("false"), nil
	case crawlWebhookModeDefault:
		return []byte(`""`), nil
	case crawlWebhookModeNull:
		return []byte("null"), nil
	default:
		return nil, errors.New("use a CrawlWebhook constructor")
	}
}

// UnmarshalJSON decodes any of the 7 crawl webhook union branches.
func (w *CrawlWebhook) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*w = *NullCrawlWebhook()
		return nil
	}
	var flag bool
	if err := json.Unmarshal(trimmed, &flag); err == nil {
		if flag {
			return errors.New("crawl webhook boolean must be false")
		}
		*w = *DisableCrawlWebhook()
		return nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		if text == "" {
			*w = *DefaultCrawlWebhook()
		} else {
			*w = *CrawlWebhookURL(text)
		}
		return nil
	}
	var object struct {
		ID       string   `json:"id"`
		Endpoint string   `json:"endpoint"`
		URL      string   `json:"url"`
		Events   []string `json:"events"`
	}
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return err
	}
	if object.ID != "" {
		*w = *CrawlWebhookByID(object.ID)
		return nil
	}
	if object.Endpoint != "" {
		*w = *CrawlWebhookEndpoint(object.Endpoint)
		return nil
	}
	*w = *CrawlWebhookWithEvents(object.URL, object.Events...)
	return nil
}

// BatchParams are the inputs of CreateBatch.
type BatchParams struct {
	// Items are the URLs of the batch. At least one is required.
	Items []BatchInputItem `json:"items"`
	// Country is the two-letter ISO 3166-1 code of the country to scrape from.
	Country string `json:"country,omitempty"`
	// Parser extracts structured data from each page.
	Parser *Parser `json:"parser,omitempty"`
	// LinksOnPage filters the links of each page.
	LinksOnPage *LinksOnPage `json:"links_on_page,omitempty"`
	// Metadata are your key-value pairs for the batch.
	Metadata map[string]string `json:"metadata,omitempty"`
	// Webhook receives batch events. Nil sends no webhook.
	Webhook *Webhook `json:"webhook,omitempty"`
	// Storage sets how long the API keeps the batch results. The API
	// contract allows an ExpiresIn from "1d" to "365d". Nil leaves the API
	// default, "7d".
	Storage *Storage `json:"storage,omitempty"`
	// CompletionWindow sets how long the batch may run ("10m", "30m", "45m",
	// or "1h" through "16h").
	CompletionWindow string `json:"completion_window,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// BatchUpdateParams are the inputs of UpdateBatch. An empty-string value
// deletes that metadata key. A nil Metadata map is refused rather than sent
// as null.
type BatchUpdateParams struct {
	// Metadata are the keys to set or, with an empty value, to delete.
	Metadata map[string]string `json:"metadata"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// CrawlParams are the inputs of CreateCrawl.
type CrawlParams struct {
	// StartURL is the first page of the crawl: an absolute http or https URL,
	// sent exactly as given.
	StartURL string `json:"start_url"`
	// MaxPages limits the crawl, from 1 to 2^53-1. Nil leaves the API default.
	MaxPages *int64 `json:"max_pages,omitempty"`
	// MaxDepth limits the link depth, from 1 to 2^53-1.
	MaxDepth *int64 `json:"max_depth,omitempty"`
	// IncludeURLs lists the URL patterns to crawl.
	IncludeURLs []string `json:"include_urls,omitempty"`
	// ExcludeURLs lists the URL patterns to skip.
	ExcludeURLs []string `json:"exclude_urls,omitempty"`
	// IncludeExternal also crawls links to other websites.
	IncludeExternal *bool `json:"include_external,omitempty"`
	// IncludeSubdomain also crawls the subdomains of the start URL.
	IncludeSubdomain *bool `json:"include_subdomain,omitempty"`
	// SearchQuery orders the pages by how well they match this text.
	SearchQuery string `json:"search_query,omitempty"`
	// TopN keeps this many of the best matching links per page, from 1 to 2^53-1.
	TopN *int64 `json:"top_n,omitempty"`
	// Webhook is a URL that the API calls when the crawl ends: an absolute
	// http or https URL, sent exactly as given. Empty sends no webhook.
	// Use WebhookConfig for the expanded webhook union (object, ID, false, null).
	Webhook string `json:"webhook,omitempty"`
	// WebhookConfig sets the expanded webhook union on the "webhook" JSON field.
	// Cannot be combined with a non-empty Webhook string.
	WebhookConfig *CrawlWebhook `json:"-"`
	// WebhookURL is the legacy webhook_url alias (ignored when webhook is set).
	WebhookURL string `json:"webhook_url,omitempty"`
	// Timeout ends the crawl after this many seconds, from 1 to 2^53-1,
	// with the pages finished by then.
	Timeout *int64 `json:"timeout,omitempty"`
	// FollowRobotsTXT makes the crawl respect robots.txt.
	FollowRobotsTXT *bool `json:"follow_robots_txt,omitempty"`
	// ScrapeOptions is a JSON object with the scrape settings of each page.
	ScrapeOptions json.RawMessage `json:"scrape_options,omitempty"`
	// Storage sets how long the API keeps the results. It follows the
	// Olostep API reference; the OpenAPI contract does not list it.
	Storage *Storage `json:"storage,omitempty"`
	// Metadata attaches key-value metadata to the crawl.
	Metadata *MetadataUpdate `json:"metadata,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// MarshalJSON encodes CrawlParams, emitting WebhookConfig on the "webhook" key
// when set while keeping the plain string Webhook field backwards-compatible.
func (p CrawlParams) MarshalJSON() ([]byte, error) {
	type crawlParams CrawlParams
	if p.WebhookConfig == nil {
		return json.Marshal(crawlParams(p))
	}
	wire := struct {
		crawlParams
		Webhook *CrawlWebhook `json:"webhook"`
	}{
		crawlParams: crawlParams(p),
		Webhook:     p.WebhookConfig,
	}
	return json.Marshal(wire)
}

// UnmarshalJSON decodes CrawlParams, routing a non-empty string "webhook" into
// Webhook and any other webhook union branch into WebhookConfig while keeping
// preset fields on p when omitted from data.
func (p *CrawlParams) UnmarshalJSON(data []byte) error {
	type crawlParams CrawlParams
	wire := struct {
		crawlParams
		Webhook json.RawMessage `json:"webhook"`
	}{crawlParams: crawlParams(*p)}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*p = CrawlParams(wire.crawlParams)
	if len(wire.Webhook) == 0 {
		return nil
	}
	p.Webhook = ""
	p.WebhookConfig = nil
	var urlText string
	if err := json.Unmarshal(wire.Webhook, &urlText); err == nil && urlText != "" {
		p.Webhook = urlText
		return nil
	}
	var hook CrawlWebhook
	if err := json.Unmarshal(wire.Webhook, &hook); err != nil {
		return err
	}
	p.WebhookConfig = &hook
	return nil
}

// MapParams are the inputs of CreateMap.
type MapParams struct {
	// URL is the website to map: an absolute http or https URL, sent exactly as given.
	URL string `json:"url"`
	// SearchQuery orders the URLs by how well they match this text.
	SearchQuery string `json:"search_query,omitempty"`
	// TopN keeps this many of the best matching URLs, from 1 to 2^53-1.
	TopN *int64 `json:"top_n,omitempty"`
	// IncludeSubdomain also maps the subdomains of the URL.
	IncludeSubdomain *bool `json:"include_subdomain,omitempty"`
	// IncludeURLs lists the URL patterns to keep.
	IncludeURLs []string `json:"include_urls,omitempty"`
	// ExcludeURLs lists the URL patterns to leave out.
	ExcludeURLs []string `json:"exclude_urls,omitempty"`
	// Cursor continues a previous map. Use the cursor of that response.
	Cursor *string `json:"cursor,omitempty"`
	// Storage sets how long the API keeps the result. It follows the Olostep
	// API reference; the OpenAPI contract does not list it.
	Storage *Storage `json:"storage,omitempty"`
	// Metadata attaches key-value metadata to the map.
	Metadata *MetadataUpdate `json:"metadata,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// AnswerParams are the inputs of CreateAnswer.
type AnswerParams struct {
	// Task is the question or the research task.
	Task string `json:"task"`
	// JSONFormat describes the shape of the answer, as the json_format field
	// of the REST API: a JSON string or a JSON object.
	JSONFormat json.RawMessage `json:"json_format,omitempty"`
	// Storage sets how long the API keeps the result. It follows the Olostep
	// API reference; the OpenAPI contract does not list it.
	Storage *Storage `json:"storage,omitempty"`
	// Metadata attaches key-value metadata to the answer.
	Metadata *MetadataUpdate `json:"metadata,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// BatchItemsParams are the query parameters of ListBatchItems.
type BatchItemsParams struct {
	// Status filters the items. Without a status, the API in practice returns
	// only the items that completed, as with BatchItemCompleted. Failed items
	// appear only with BatchItemFailed, so use it to count failures.
	Status string
	// Cursor is the cursor of the previous page, from -(2^53-1) to 2^53-1.
	// Nil reads the first page.
	Cursor *int64
	// Limit is the page size. The client checks only the range of the API
	// contract, -(2^53-1) to 2^53-1. Nil leaves the API default.
	Limit *int64
}

// CrawlPagesParams are the query parameters of ListCrawlPages.
type CrawlPagesParams struct {
	// Cursor is the cursor of the previous page, from -(2^53-1) to 2^53-1.
	// Nil reads the first page.
	Cursor *int64
	// Limit is the page size. The client checks only the range of the API
	// contract, -(2^53-1) to 2^53-1. Nil leaves the API default.
	Limit *int64
	// SearchQuery orders the pages by how well they match this text.
	SearchQuery string
	// Deprecated: the REST API deprecates formats on this operation. Use
	// Retrieve with each page's RetrieveID for page content.
	Formats []string
}

// RetrieveParams are the inputs of Retrieve.
type RetrieveParams struct {
	// RetrieveID is the retrieve_id of a scrape, a batch item, or a crawl page.
	RetrieveID string
	// Formats are the formats to return, such as "markdown" or "html".
	Formats []string
}
