package olostep

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

// Resource is the common shape of scrape, batch, crawl, map, answer, and
// search responses. It is partial: Result stays raw JSON, Status stays a
// string, and APIResponse.Raw keeps every returned field. Counts that the
// API documents as numbers use json.Number; ExactInt64 converts them.
type Resource struct {
	// ID identifies the scrape, batch, crawl, map, answer, or search.
	ID string `json:"id"`
	// Object names the kind of resource, such as "batch".
	Object string `json:"object"`
	// Status is the job status, such as StatusInProgress or StatusCompleted.
	Status string `json:"status"`
	// RetrieveID reads the stored content with Retrieve.
	RetrieveID string `json:"retrieve_id"`
	// Result is the result object, as raw JSON.
	Result json.RawMessage `json:"result"`
	// Metadata are the key-value pairs of the resource, as raw JSON.
	Metadata json.RawMessage `json:"metadata"`
	// TotalURLs is the number of URLs in a batch.
	TotalURLs *json.Number `json:"total_urls"`
	// CompletedURLs is the number of finished URLs in a batch.
	CompletedURLs *json.Number `json:"completed_urls"`
	// PagesCount is the number of pages that a crawl finished.
	PagesCount *json.Number `json:"pages_count"`
	// URLs are the URLs that a map found.
	URLs []string `json:"urls"`
	// Cursor continues a map. Nil means that there are no more URLs.
	Cursor *string `json:"cursor"`
	// CreditsConsumed is the number of credits that the job used.
	CreditsConsumed *json.Number `json:"credits_consumed"`
	// CostUSD is the cost of the job in US dollars.
	CostUSD *float64 `json:"cost_usd"`
	// Error is the error object of a batch. The API sets it when some
	// results could not be written to storage. The client reads it only
	// when Object is "batch". For other resources, a field with this name
	// stays in APIResponse.Raw only. Nil means that there is no error object.
	Error *BatchErrorInfo `json:"error"`
}

// UnmarshalJSON reads the count fields as JSON numbers. A number written
// as a string, such as "2", is refused.
func (r *Resource) UnmarshalJSON(data []byte) error {
	type plain Resource
	var wire struct {
		plain
		TotalURLs       json.RawMessage `json:"total_urls"`
		CompletedURLs   json.RawMessage `json:"completed_urls"`
		PagesCount      json.RawMessage `json:"pages_count"`
		CreditsConsumed json.RawMessage `json:"credits_consumed"`
		Error           json.RawMessage `json:"error"`
		URLs            json.RawMessage `json:"urls"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = Resource(wire.plain)
	numbers := []struct {
		name   string
		raw    json.RawMessage
		target **json.Number
	}{
		{"total_urls", wire.TotalURLs, &r.TotalURLs},
		{"completed_urls", wire.CompletedURLs, &r.CompletedURLs},
		{"pages_count", wire.PagesCount, &r.PagesCount},
		{"credits_consumed", wire.CreditsConsumed, &r.CreditsConsumed},
	}
	for _, n := range numbers {
		value, err := numberField(n.name, n.raw)
		if err != nil {
			return err
		}
		*n.target = value
	}
	// A null in the list of map URLs is an error, not an empty string.
	if len(wire.URLs) > 0 && !bytes.Equal(wire.URLs, []byte("null")) {
		var urls []*string
		if err := json.Unmarshal(wire.URLs, &urls); err != nil {
			return &fieldError{"urls", err}
		}
		r.URLs = make([]string, len(urls))
		for i, u := range urls {
			if u == nil {
				return &fieldError{"urls", errors.New("urls must hold strings")}
			}
			r.URLs[i] = *u
		}
	}
	// Only batches have an error object in the contract. Another resource
	// with an error field of another shape still decodes.
	if r.Object == "batch" && len(wire.Error) > 0 && !bytes.Equal(wire.Error, []byte("null")) {
		var batchError BatchErrorInfo
		if err := json.Unmarshal(wire.Error, &batchError); err != nil {
			return inField("error", err)
		}
		r.Error = &batchError
	}
	return nil
}

// batchErrorFields are the fields that the API contract requires in the
// error object of a batch.
var batchErrorFields = []field{{"type", kindString}, {"message", kindString}}

// batchErrorNames are the JSON names of the fields of BatchErrorInfo.
var batchErrorNames = jsonNames(reflect.TypeOf(BatchErrorInfo{}))

// BatchErrorInfo is the error object of a batch response. The API sets it
// when some results could not be written to storage. type and message are
// required strings. Without them, the response returns DecodeError.
type BatchErrorInfo struct {
	// Type is the kind of error, such as "storage_write_failed".
	Type string `json:"type"`
	// Message describes the error.
	Message string `json:"message"`
}

// UnmarshalJSON requires the fields of batchErrorFields as JSON strings, and
// refuses keys that differ from a field name only in letter case.
func (e *BatchErrorInfo) UnmarshalJSON(data []byte) error {
	if err := checkObject(data, batchErrorFields, batchErrorNames); err != nil {
		return err
	}
	type plain BatchErrorInfo
	return modelError[BatchErrorInfo](json.Unmarshal(data, (*plain)(e)))
}

// batchItemFields are the fields that the API contract requires in each batch item.
var batchItemFields = []field{{"custom_id", kindString}, {"retrieve_id", kindString}, {"url", kindString}}

// batchItemNames are the JSON names of the fields of BatchItem.
var batchItemNames = jsonNames(reflect.TypeOf(BatchItem{}))

// BatchItem is one finished item of a batch. custom_id, retrieve_id, and
// url are required strings; without them, the page returns DecodeError.
type BatchItem struct {
	// CustomID is the item's custom ID. The API always returns a string: a
	// request custom_id of 7 comes back as "7", and an item without one
	// gets a generated ID.
	CustomID string `json:"custom_id"`
	// RetrieveID reads the item's content with Retrieve.
	RetrieveID string `json:"retrieve_id"`
	// URL is the page of the item.
	URL string `json:"url"`
	// Status is the item status, such as BatchItemCompleted.
	Status string `json:"status"`
	// Error describes a failed item, as raw JSON.
	Error json.RawMessage `json:"error"`
	// Metadata are the key-value pairs of the item, as raw JSON.
	Metadata json.RawMessage `json:"metadata"`
}

// UnmarshalJSON requires the fields of batchItemFields as JSON strings, and
// refuses keys that differ from a field name only in letter case.
func (i *BatchItem) UnmarshalJSON(data []byte) error {
	if err := checkObject(data, batchItemFields, batchItemNames); err != nil {
		return err
	}
	type plain BatchItem
	return modelError[BatchItem](json.Unmarshal(data, (*plain)(i)))
}

// BatchItemsPage is one page of ListBatchItems. The API contract defines
// items_count and cursor as integers; whole numbers such as 2.0 or 2e0 are
// accepted, and fractions or strings return DecodeError.
type BatchItemsPage struct {
	// ID is the batch ID.
	ID string `json:"id"`
	// Object is "batch".
	Object string `json:"object"`
	// Status is the batch status.
	Status string `json:"status"`
	// Items are the finished items of this page.
	Items []BatchItem `json:"items"`
	// ItemsCount is the number of items on this page.
	ItemsCount *int64 `json:"items_count"`
	// Cursor reads the next page. Nil means that this is the last page.
	Cursor *int64 `json:"cursor"`
}

// UnmarshalJSON reads items_count and cursor as exact JSON integers.
func (p *BatchItemsPage) UnmarshalJSON(data []byte) error {
	type plain BatchItemsPage
	var wire struct {
		plain
		ItemsCount json.RawMessage `json:"items_count"`
		Cursor     json.RawMessage `json:"cursor"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return inField("items", err)
	}
	count, err := wholeNumberField("items_count", wire.ItemsCount)
	if err != nil {
		return err
	}
	cursor, err := wholeNumberField("cursor", wire.Cursor)
	if err != nil {
		return err
	}
	*p = BatchItemsPage(wire.plain)
	p.ItemsCount, p.Cursor = count, cursor
	return nil
}

// crawlPageFields are the fields that the API contract requires in each crawl page.
var crawlPageFields = []field{{"id", kindString}, {"retrieve_id", kindString}, {"url", kindString}}

// crawlPageNames are the JSON names of the fields of CrawlPage.
var crawlPageNames = jsonNames(reflect.TypeOf(CrawlPage{}))

// CrawlPage is one page that a crawl finished. id, retrieve_id, and url are
// required strings; without them, the page returns DecodeError.
type CrawlPage struct {
	// ID identifies the page.
	ID string `json:"id"`
	// RetrieveID reads the page content with Retrieve.
	RetrieveID string `json:"retrieve_id"`
	// URL is the address of the page.
	URL string `json:"url"`
	// IsExternal reports whether the page is on another website.
	IsExternal *bool `json:"is_external"`
	// HTMLContent is the HTML of the page, when the request asked for it.
	HTMLContent *string `json:"html_content"`
	// MarkdownContent is the Markdown of the page, when the request asked for it.
	MarkdownContent *string `json:"markdown_content"`
}

// UnmarshalJSON requires the fields of crawlPageFields as JSON strings, and
// refuses keys that differ from a field name only in letter case.
func (p *CrawlPage) UnmarshalJSON(data []byte) error {
	if err := checkObject(data, crawlPageFields, crawlPageNames); err != nil {
		return err
	}
	type plain CrawlPage
	return modelError[CrawlPage](json.Unmarshal(data, (*plain)(p)))
}

// CrawlPagesPage is one page of ListCrawlPages. The API contract defines
// pages_count and cursor as numbers, so a fraction decodes; ForEachCrawlPage
// accepts only whole-number cursors. A string returns DecodeError.
type CrawlPagesPage struct {
	// CrawlID is the crawl ID.
	CrawlID string `json:"crawl_id"`
	// Object is "crawl".
	Object string `json:"object"`
	// Status is the crawl status.
	Status string `json:"status"`
	// SearchQuery is the search query of the crawl, if any.
	SearchQuery *string `json:"search_query"`
	// PagesCount is the number of pages that the crawl finished.
	PagesCount *json.Number `json:"pages_count"`
	// Pages are the finished pages of this page of results.
	Pages []CrawlPage `json:"pages"`
	// ExternalURLs lists external URLs found across the crawl.
	ExternalURLs []string `json:"external_urls"`
	// FailedURLs lists URLs that failed to scrape across the crawl.
	FailedURLs []string `json:"failed_urls"`
	// Metadata lists external and failed URLs, as raw JSON (deprecated by the API).
	Metadata json.RawMessage `json:"metadata"`
	// Cursor reads the next page. Nil means that this is the last page.
	Cursor *json.Number `json:"cursor"`
}

// UnmarshalJSON reads pages_count and cursor as JSON numbers, not strings.
func (p *CrawlPagesPage) UnmarshalJSON(data []byte) error {
	type plain CrawlPagesPage
	var wire struct {
		plain
		PagesCount json.RawMessage `json:"pages_count"`
		Cursor     json.RawMessage `json:"cursor"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return inField("pages", err)
	}
	count, err := numberField("pages_count", wire.PagesCount)
	if err != nil {
		return err
	}
	cursor, err := numberField("cursor", wire.Cursor)
	if err != nil {
		return err
	}
	*p = CrawlPagesPage(wire.plain)
	p.PagesCount, p.Cursor = count, cursor
	return nil
}

// scrapeResultNames are the JSON names of the fields of ScrapeResult.
var scrapeResultNames = jsonNames(reflect.TypeOf(ScrapeResult{}))

// ScrapeResult is the result object of a scrape, with the fields of the API
// contract. A format that the request did not ask for is nil. Large content
// can come as a hosted URL instead.
type ScrapeResult struct {
	// HTMLContent is the HTML of the page.
	HTMLContent *string `json:"html_content"`
	// MarkdownContent is the Markdown of the page.
	MarkdownContent *string `json:"markdown_content"`
	// TextContent is the plain text of the page.
	TextContent *string `json:"text_content"`
	// JSONContent is the structured data of the page, as a JSON string.
	JSONContent *string `json:"json_content"`
	// HTMLHostedURL is a URL of the HTML, for large content.
	HTMLHostedURL *string `json:"html_hosted_url"`
	// MarkdownHostedURL is a URL of the Markdown, for large content.
	MarkdownHostedURL *string `json:"markdown_hosted_url"`
	// TextHostedURL is a URL of the plain text, for large content.
	TextHostedURL *string `json:"text_hosted_url"`
	// JSONHostedURL is a URL of the JSON content, for large content.
	JSONHostedURL *string `json:"json_hosted_url"`
	// ScreenshotHostedURL is a URL of the screenshot of the page.
	ScreenshotHostedURL *string `json:"screenshot_hosted_url"`
	// LinksOnPage are the links of the page, as raw JSON.
	LinksOnPage json.RawMessage `json:"links_on_page"`
	// PageMetadata is the metadata of the page, as raw JSON.
	PageMetadata json.RawMessage `json:"page_metadata"`
}

// ScrapeResult decodes the result of CreateScrape or GetScrape. If the
// result is missing, null, or not a JSON object, if a text field is not a
// string or null, or if a key differs from a field name only in letter case, it
// returns DecodeError. Its message never shows the result. RawBody returns
// the result, and errors.Unwrap returns the cause. Its StatusCode is 0,
// because a Resource does not keep the status.
func (r Resource) ScrapeResult() (*ScrapeResult, error) {
	var result ScrapeResult
	err := checkObject(r.Result, nil, scrapeResultNames)
	if err == nil {
		err = json.Unmarshal(r.Result, &result)
	}
	if err != nil {
		return nil, newDecodeError[ScrapeResult](exchange{body: bytes.Clone(r.Result)}, err)
	}
	return &result, nil
}

// Content is stored content that Retrieve returns. JSON content returned as
// a string stays a string. The API contract allows the success field to be
// absent; when it is present, it must be true, or Retrieve returns
// DecodeError.
type Content struct {
	// HTMLContent is the HTML, when the request asked for it.
	HTMLContent *string `json:"html_content"`
	// MarkdownContent is the Markdown, when the request asked for it.
	MarkdownContent *string `json:"markdown_content"`
	// JSONContent is the JSON content, as a string.
	JSONContent *string `json:"json_content"`
	// HTMLHostedURL is a URL of the HTML, for large content.
	HTMLHostedURL *string `json:"html_hosted_url"`
	// MarkdownHostedURL is a URL of the Markdown, for large content.
	MarkdownHostedURL *string `json:"markdown_hosted_url"`
	// JSONHostedURL is a URL of the JSON content, for large content.
	JSONHostedURL *string `json:"json_hosted_url"`
	// SizeExceeded reports that the content is too large to return inline.
	SizeExceeded *bool `json:"size_exceeded"`
}

// successKey is the field of a Retrieve response that must be true when present.
const successKey = "success"

// UnmarshalJSON refuses a success field that is present with any value
// other than true, also when its name differs only in letter case.
func (c *Content) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, value := range fields {
		if strings.EqualFold(key, successKey) && (key != successKey || string(bytes.TrimSpace(value)) != "true") {
			return &fieldError{successKey, errNotSuccessful}
		}
	}
	type plain Content
	return json.Unmarshal(data, (*plain)(c))
}

// BatchCancellation is the result of CancelBatch: the item counts of the
// batch. The API contract defines each count as a whole number from 0 to
// 2^53-1.
type BatchCancellation struct {
	// TotalCount is the number of items in the batch.
	TotalCount int64 `json:"total_count"`
	// DoneCount is the number of items that finished before the cancellation.
	DoneCount int64 `json:"done_count"`
	// InFlightCount is the number of items that were running. They can still finish.
	InFlightCount int64 `json:"in_flight_count"`
	// CanceledCount is the number of queued items that the API canceled.
	CanceledCount int64 `json:"canceled_count"`
}

// UnmarshalJSON reads each count exactly. Whole numbers such as 2.0 are accepted.
func (b *BatchCancellation) UnmarshalJSON(data []byte) error {
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	counts := []struct {
		name   string
		target *int64
	}{{"total_count", &b.TotalCount}, {"done_count", &b.DoneCount}, {"in_flight_count", &b.InFlightCount}, {"canceled_count", &b.CanceledCount}}
	for _, count := range counts {
		value, err := wholeNumberField(count.name, wire[count.name])
		if err != nil {
			return err
		}
		if value != nil {
			*count.target = *value
		}
	}
	return nil
}
