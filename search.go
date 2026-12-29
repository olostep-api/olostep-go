package olostep

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

const (
	minSearchLimit         = 1
	maxSearchLimit         = 25
	minSearchScrapeTimeout = 1
	maxSearchScrapeTimeout = 60
)

// SearchScrapeOptions asks the search to also scrape each result.
type SearchScrapeOptions struct {
	// Formats are the scrape formats, such as "markdown" or "html".
	Formats []string `json:"formats,omitempty"`
	// RemoveCSSSelectors names the elements to remove from each result page.
	RemoveCSSSelectors string `json:"remove_css_selectors,omitempty"`
	// Timeout bounds the scrape of each result, from 1 to 60 seconds.
	Timeout *int64 `json:"timeout,omitempty"`
}

// SearchParams are the inputs of CreateSearch.
type SearchParams struct {
	// Query is the search in natural language. It is required unless
	// Category is a people or companies search with parameters.
	Query string `json:"query"`
	// Limit is the number of links to return, from 1 to 25.
	Limit *int64 `json:"limit,omitempty"`
	// IncludeDomains limits the results to these domains. Nil leaves the
	// filter out, and an empty slice is sent as [].
	IncludeDomains []string `json:"include_domains,omitempty"`
	// ExcludeDomains leaves out results from these domains. Nil leaves the
	// filter out, and an empty slice is sent as [].
	ExcludeDomains []string `json:"exclude_domains,omitempty"`
	// FastMode asks for a direct, low-latency search with the query as
	// written. It follows the Olostep API reference; the OpenAPI contract
	// does not list it.
	FastMode *bool `json:"fast_mode,omitempty"`
	// ScrapeOptions also scrapes each result.
	ScrapeOptions *SearchScrapeOptions `json:"scrape_options,omitempty"`
	// Storage sets how long the API keeps the result. It follows the Olostep
	// API reference; the OpenAPI contract does not list it.
	Storage *Storage `json:"storage,omitempty"`
	// ZeroDataRetention true asks the API not to store the result: it comes
	// back inline, and the API keeps only the search ID, the creation time,
	// and a redacted query. The API refuses it together with Storage or
	// ScrapeOptions, so the client refuses that combination before sending.
	ZeroDataRetention *bool `json:"zero_data_retention,omitempty"`
	// Category selects a web, people, or companies search. Nil is a web search.
	Category *SearchCategory `json:"category,omitempty"`
	// Metadata attaches key-value metadata to the search.
	Metadata *MetadataUpdate `json:"metadata,omitempty"`
	// IdempotencyKey sends an Idempotency-Key request header when non-empty.
	IdempotencyKey string `json:"-"`
}

// CreateSearch runs a web search, or a people or companies search with a
// Category. For a people or companies search, this response is the only
// place with the results; GetSearch cannot read them later.
func (c *Client) CreateSearch(ctx context.Context, p SearchParams) (*APIResponse[Resource], error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	headers, err := idempotencyHeaders(p.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	return request[Resource](ctx, c, call{method: http.MethodPost, path: apiPrefix + searchesCollection, body: p, headers: headers, required: searchFields})
}

// GetSearch reads a web search by its ID. For a people or companies
// search, the API returns 404 and GetSearch returns APIError: the results
// of those categories come only in the response of CreateSearch, so keep
// that response.
func (c *Client) GetSearch(ctx context.Context, id string) (*APIResponse[Resource], error) {
	return getResource(ctx, c, searchesCollection, id, searchFields)
}

func (p SearchParams) validate() error {
	if err := checkRange(queryLimit, p.Limit, minSearchLimit, maxSearchLimit); err != nil {
		return err
	}
	if p.ScrapeOptions != nil {
		if err := checkRange("scrape_options.timeout", p.ScrapeOptions.Timeout, minSearchScrapeTimeout, maxSearchScrapeTimeout); err != nil {
			return err
		}
	}
	if p.ZeroDataRetention != nil && *p.ZeroDataRetention && (p.Storage != nil || p.ScrapeOptions != nil) {
		return invalid("zero_data_retention cannot be combined with storage or scrape_options")
	}
	if err := p.Metadata.validate(false); err != nil {
		return err
	}
	return p.validateQuery()
}

// validateQuery requires a query, except for a people or companies search
// that sends parameters instead.
func (p SearchParams) validateQuery() error {
	if p.Category == nil {
		if p.Query == "" {
			return invalid("query is required")
		}
		return nil
	}
	if err := p.Category.validate(); err != nil {
		return err
	}
	if p.Query == "" && !p.Category.hasParameters() {
		return invalid("query is required unless a people or companies search has parameters")
	}
	return nil
}

// Search category types.
const (
	categoryAny       = "any"
	categoryPeople    = "people"
	categoryCompanies = "companies"
)

// PeopleSearchParameters contains optional filters for a people search.
// A string filter that is set must not be empty.
type PeopleSearchParameters struct {
	// Name is the name of the person.
	Name *string `json:"name,omitempty"`
	// JobTitle is the job title, such as "Engineer".
	JobTitle *string `json:"job_title,omitempty"`
	// Location is a place, such as a city or a country.
	Location *string `json:"location,omitempty"`
	// YearsOfExperience is from 0 to 2^53-1.
	YearsOfExperience *int64 `json:"years_of_experience,omitempty"`
	// CurrentEmployer is the name of the current employer.
	CurrentEmployer *string `json:"current_employer,omitempty"`
}

// CompanySearchParameters contains optional filters for a company search.
// A string filter that is set must not be empty.
type CompanySearchParameters struct {
	// Name is the name of the company.
	Name *string `json:"name,omitempty"`
	// Location is a place, such as a city or a country.
	Location *string `json:"location,omitempty"`
	// Size is the number of employees, from 1 to 2^53-1.
	Size *int64 `json:"size,omitempty"`
	// RevenueUSD is the yearly revenue in US dollars, from 0 to 2^53-1.
	RevenueUSD *int64 `json:"revenue_usd,omitempty"`
}

// SearchCategory selects a search category. Create it with
// AnySearchCategory, PeopleSearchCategory, or CompaniesSearchCategory.
type SearchCategory struct {
	kind      string
	people    *PeopleSearchParameters
	companies *CompanySearchParameters
}

// AnySearchCategory is the web search. It requires a query.
func AnySearchCategory() *SearchCategory {
	return &SearchCategory{kind: categoryAny}
}

// PeopleSearchCategory searches people profiles. Nil parameters are left out,
// and an empty struct is sent as {}. Without parameters, the search needs a query.
func PeopleSearchCategory(parameters *PeopleSearchParameters) *SearchCategory {
	return &SearchCategory{kind: categoryPeople, people: parameters}
}

// CompaniesSearchCategory searches company profiles. Nil parameters are left
// out, and an empty struct is sent as {}. Without parameters, the search
// needs a query.
func CompaniesSearchCategory(parameters *CompanySearchParameters) *SearchCategory {
	return &SearchCategory{kind: categoryCompanies, companies: parameters}
}

// MarshalJSON writes the category as {"type": ..., "parameters": ...}.
func (c SearchCategory) MarshalJSON() ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	var parameters any
	if c.people != nil {
		parameters = c.people
	}
	if c.companies != nil {
		parameters = c.companies
	}
	return json.Marshal(struct {
		Type       string `json:"type"`
		Parameters any    `json:"parameters,omitempty"`
	}{Type: c.kind, Parameters: parameters})
}

// UnmarshalJSON reads {"type": ..., "parameters": ...}, the form that
// MarshalJSON writes, so that SearchParams keep their category through a
// JSON round trip. It refuses an unknown type and parameters on "any".
func (c *SearchCategory) UnmarshalJSON(data []byte) error {
	var wire struct {
		Type       string          `json:"type"`
		Parameters json.RawMessage `json:"parameters"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	hasParameters := len(wire.Parameters) > 0 && string(wire.Parameters) != "null"
	switch wire.Type {
	case categoryAny:
		if hasParameters {
			return errors.New("search category any has no parameters")
		}
		*c = *AnySearchCategory()
	case categoryPeople:
		var parameters *PeopleSearchParameters
		if hasParameters {
			if err := json.Unmarshal(wire.Parameters, &parameters); err != nil {
				return err
			}
		}
		*c = *PeopleSearchCategory(parameters)
	case categoryCompanies:
		var parameters *CompanySearchParameters
		if hasParameters {
			if err := json.Unmarshal(wire.Parameters, &parameters); err != nil {
				return err
			}
		}
		*c = *CompaniesSearchCategory(parameters)
	default:
		return fmt.Errorf("unknown search category type %q", wire.Type)
	}
	return nil
}

func (c SearchCategory) hasParameters() bool {
	return c.people != nil || c.companies != nil
}

func (c SearchCategory) validate() error {
	switch c.kind {
	case categoryAny:
		return nil
	case categoryPeople:
		return validatePeople(c.people)
	case categoryCompanies:
		return validateCompanies(c.companies)
	default:
		return invalid("use a search category constructor")
	}
}

func validatePeople(p *PeopleSearchParameters) error {
	if p == nil {
		return nil
	}
	if emptySearchText(p.Name, p.JobTitle, p.Location, p.CurrentEmployer) {
		return invalid("people filters must be non-empty strings")
	}
	return checkRange("years_of_experience", p.YearsOfExperience, 0, maxSafeInteger)
}

func validateCompanies(p *CompanySearchParameters) error {
	if p == nil {
		return nil
	}
	if emptySearchText(p.Name, p.Location) {
		return invalid("company filters must be non-empty strings")
	}
	if err := checkRange("size", p.Size, 1, maxSafeInteger); err != nil {
		return err
	}
	return checkRange("revenue_usd", p.RevenueUSD, 0, maxSafeInteger)
}

func emptySearchText(fields ...*string) bool {
	for _, field := range fields {
		if field != nil && *field == "" {
			return true
		}
	}
	return false
}

// MarshalJSON distinguishes omitted search domain filters from explicit empty
// lists, and leaves out an empty query for a category search.
func (p SearchParams) MarshalJSON() ([]byte, error) {
	type searchParams SearchParams
	wire := struct {
		searchParams
		Query          *string   `json:"query,omitempty"`
		IncludeDomains *[]string `json:"include_domains,omitempty"`
		ExcludeDomains *[]string `json:"exclude_domains,omitempty"`
	}{searchParams: searchParams(p)}
	if p.Query != "" || p.Category == nil {
		wire.Query = &p.Query
	}
	if p.IncludeDomains != nil {
		wire.IncludeDomains = &p.IncludeDomains
	}
	if p.ExcludeDomains != nil {
		wire.ExcludeDomains = &p.ExcludeDomains
	}
	return json.Marshal(wire)
}

// SearchResult exposes category rows and the filters reported by the server.
// Raw objects preserve fields added by the API.
type SearchResult struct {
	// Links are the web results, each a raw JSON object with a "url".
	Links []json.RawMessage `json:"links"`
	// People are the rows of a people search, as raw JSON objects.
	People []json.RawMessage `json:"people"`
	// Companies are the rows of a companies search, as raw JSON objects.
	Companies []json.RawMessage `json:"companies"`
	// Parameters are the filters that the server used.
	Parameters map[string]json.RawMessage `json:"parameters"`
}

// SearchResult decodes the result of CreateSearch or GetSearch. It returns
// nil when the response has no result, and an error when a row of Links,
// People, or Companies is not a JSON object, or a link has no string url.
func (r Resource) SearchResult() (*SearchResult, error) {
	if len(r.Result) == 0 {
		return nil, nil
	}
	var result *SearchResult
	if err := json.Unmarshal(r.Result, &result); err != nil {
		return nil, fmt.Errorf("olostep: search result could not be decoded: %w", err)
	}
	if result != nil {
		for _, rows := range [][]json.RawMessage{result.Links, result.People, result.Companies} {
			for _, row := range rows {
				if row = bytes.TrimSpace(row); len(row) == 0 || row[0] != '{' {
					return nil, errors.New("olostep: each search result row must be a JSON object")
				}
			}
		}
		for _, link := range result.Links {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(link, &fields); err != nil {
				return nil, fmt.Errorf("olostep: search result could not be decoded: %w", err)
			}
			if url := bytes.TrimSpace(fields["url"]); len(url) == 0 || url[0] != '"' {
				return nil, errors.New("olostep: each search link must have a string url")
			}
		}
	}
	return result, nil
}
