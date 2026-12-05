package olostep

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// searchResponse is a search response with the required fields.
func searchResponse(result string) string {
	return `{"id":"search_1","created":1,"query":"q","result":` + result + `}`
}

// checkSearchRequest fails the test unless rec saw one POST /v1/searches with body.
func checkSearchRequest(t *testing.T, rec *recorder, body string) {
	t.Helper()
	if rec.count() != 1 {
		t.Fatalf("requests: %d", rec.count())
	}
	r := rec.requests[0]
	if r.Method != http.MethodPost || r.URL.Path != "/v1/searches" || r.Header.Get("Authorization") != "Bearer fixture-key" {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	}
	if err := sameJSON(rec.payloads[0], []byte(body)); err != nil {
		t.Errorf("request body: %v", err)
	}
}

func TestSearchRequestsAndResults(t *testing.T) {
	client, rec := recordingClient(t, searchResponse(`{"links":[{"url":"https://example.com","new_field":1}]}`))
	response, err := client.CreateSearch(context.Background(), SearchParams{Query: "old", IncludeDomains: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	checkSearchRequest(t, rec, `{"query":"old","include_domains":[]}`)
	result, err := response.Data.SearchResult()
	if err != nil || result == nil || len(result.Links) != 1 {
		t.Fatalf("missing search links: %+v %v", result, err)
	}
	if string(result.Links[0]) != `{"url":"https://example.com","new_field":1}` {
		t.Fatalf("lost future response fields: %s", result.Links[0])
	}
}

// invalidSearches must stop before the transport.
var invalidSearches = map[string]SearchParams{
	"empty query":                     {},
	"limit zero":                      {Query: "q", Limit: Ptr(int64(0))},
	"limit too high":                  {Query: "q", Limit: Ptr(int64(maxSearchLimit + 1))},
	"scrape timeout zero":             {Query: "q", ScrapeOptions: &SearchScrapeOptions{Timeout: Ptr(int64(0))}},
	"scrape timeout too high":         {Query: "q", ScrapeOptions: &SearchScrapeOptions{Timeout: Ptr(int64(maxSearchScrapeTimeout + 1))}},
	"zero category":                   {Query: "q", Category: &SearchCategory{}},
	"any without query":               {Category: AnySearchCategory()},
	"people without query or filters": {Category: PeopleSearchCategory(nil)},
	"companies without query":         {Category: CompaniesSearchCategory(nil)},
	"empty people filter":             {Category: PeopleSearchCategory(&PeopleSearchParameters{JobTitle: Ptr("")})},
	"years of experience too high":    {Category: PeopleSearchCategory(&PeopleSearchParameters{YearsOfExperience: Ptr(int64(maxSafeInteger + 1))})},
	"company size zero":               {Category: CompaniesSearchCategory(&CompanySearchParameters{Size: Ptr(int64(0))})},
	"negative revenue":                {Category: CompaniesSearchCategory(&CompanySearchParameters{RevenueUSD: Ptr(int64(-1))})},
}

func TestInvalidSearchStopsBeforeTransport(t *testing.T) {
	client := refusingClient(t)
	for name, params := range invalidSearches {
		_, err := client.CreateSearch(context.Background(), params)
		expectValidation(t, name, err)
	}
}

func TestSearchResultDecodeErrorHasContext(t *testing.T) {
	_, err := Resource{Result: []byte(`{"links":"not a list"}`)}.SearchResult()
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) || !strings.Contains(err.Error(), "search result") {
		t.Fatalf("expected a wrapped decode error, got %v", err)
	}
}

func TestSearchCategoryRequestsAndResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params SearchParams
		body   string
	}{
		{"query only", SearchParams{Query: "example query"}, `{"query":"example query"}`},
		{"any", SearchParams{Query: "news", Category: AnySearchCategory()}, `{"query":"news","category":{"type":"any"}}`},
		{"omitted parameters", SearchParams{Query: "firms", Category: CompaniesSearchCategory(nil)}, `{"query":"firms","category":{"type":"companies"}}`},
		{"explicit empty", SearchParams{Category: PeopleSearchCategory(&PeopleSearchParameters{}), IncludeDomains: []string{}, ExcludeDomains: []string{}}, `{"category":{"type":"people","parameters":{}},"include_domains":[],"exclude_domains":[]}`},
		{"people filters", SearchParams{Category: PeopleSearchCategory(&PeopleSearchParameters{JobTitle: Ptr("Engineer"), Location: Ptr(" "), YearsOfExperience: Ptr(int64(0))})}, `{"category":{"type":"people","parameters":{"job_title":"Engineer","location":" ","years_of_experience":0}}}`},
		{"companies filters", SearchParams{Query: "firms", Category: CompaniesSearchCategory(&CompanySearchParameters{Size: Ptr(int64(maxSafeInteger)), RevenueUSD: Ptr(int64(0))})}, `{"query":"firms","category":{"type":"companies","parameters":{"size":9007199254740991,"revenue_usd":0}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, rec := recordingClient(t, searchResponse(`{"people":[{"name":"Ada","new_field":1}],"companies":[{"name":"Firm"}],"parameters":{"size":0}}`))
			response, err := client.CreateSearch(context.Background(), tc.params)
			if err != nil {
				t.Fatal(err)
			}
			checkSearchRequest(t, rec, tc.body)
			result, err := response.Data.SearchResult()
			if err != nil || result == nil {
				t.Fatalf("missing search result: %v", err)
			}
			if len(result.People) != 1 || len(result.Companies) != 1 || string(result.Parameters["size"]) != "0" {
				t.Fatalf("lost category rows or filters: %+v", result)
			}
			if string(result.People[0]) != `{"name":"Ada","new_field":1}` {
				t.Fatalf("lost future response fields: %s", result.People[0])
			}
		})
	}
}

// TestParameterOnlySearchWithEmptyQuery: the API answers a people or
// companies search without a query with "query": "". The required field
// is present, so the response decodes.
func TestParameterOnlySearchWithEmptyQuery(t *testing.T) {
	client, rec := recordingClient(t, `{"id":"search_2","created":1,"query":"","result":{"people":[{"name":"Ada"}]}}`)
	response, err := client.CreateSearch(context.Background(), SearchParams{
		Category: PeopleSearchCategory(&PeopleSearchParameters{JobTitle: Ptr("Engineer")}),
	})
	if err != nil {
		t.Fatal(err)
	}
	checkSearchRequest(t, rec, `{"category":{"type":"people","parameters":{"job_title":"Engineer"}}}`)
	result, err := response.Data.SearchResult()
	if err != nil || result == nil || len(result.People) != 1 {
		t.Fatalf("people rows: %+v (%v)", result, err)
	}
}

// TestGetSearchOfACategorySearchIsNotFound: the API returns 404 when
// GetSearch reads a people or companies search. The client keeps it as an
// APIError with the status code.
func TestGetSearchOfACategorySearchIsNotFound(t *testing.T) {
	client := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/searches/search_2" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		return jsonResponse(r, http.StatusNotFound, `{"object":"error","id":"e","code":"not_found","type":"invalid_request","status":404,"title":"Search not found","metadata":{}}`), nil
	})
	_, err := client.GetSearch(context.Background(), "search_2")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || !strings.Contains(string(apiErr.RawBody()), "Search not found") {
		t.Fatalf("expected a 404 APIError, got %v", err)
	}
}

// TestSearchParamsSurviveAJSONRoundTrip: a job queue can store SearchParams
// as JSON. Each category keeps its type and parameters, so CreateSearch
// sends the same body after the round trip.
func TestSearchParamsSurviveAJSONRoundTrip(t *testing.T) {
	for name, params := range map[string]SearchParams{
		"any":                    {Query: "news", Category: AnySearchCategory(), ZeroDataRetention: Ptr(true)},
		"people":                 {Category: PeopleSearchCategory(&PeopleSearchParameters{JobTitle: Ptr("Engineer"), YearsOfExperience: Ptr(int64(0))}), IncludeDomains: []string{}},
		"people without filters": {Query: "engineers", Category: PeopleSearchCategory(nil)},
		"companies":              {Query: "firms", Category: CompaniesSearchCategory(&CompanySearchParameters{Size: Ptr(int64(10)), RevenueUSD: Ptr(int64(0))})},
		"companies empty":        {Category: CompaniesSearchCategory(&CompanySearchParameters{})},
	} {
		encoded, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		var decoded SearchParams
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		client, rec := recordingClient(t, searchResponse("{}"))
		if _, err := client.CreateSearch(context.Background(), decoded); err != nil {
			t.Fatalf("%s: CreateSearch refused the decoded params: %v", name, err)
		}
		checkSearchRequest(t, rec, string(encoded))
	}
	for _, category := range []string{`{"type":"unknown"}`, `{}`, `{"type":"any","parameters":{}}`, `{"type":"people","parameters":[]}`, `"people"`} {
		var decoded SearchParams
		if err := json.Unmarshal([]byte(`{"query":"q","category":`+category+`}`), &decoded); err == nil {
			t.Errorf("category %s accepted", category)
		}
	}
}

// TestZeroDataRetention: true reaches the wire, also after decoding from
// JSON, and the client refuses it with storage or scrape_options, as the
// API does.
func TestZeroDataRetention(t *testing.T) {
	var decoded SearchParams
	if err := json.Unmarshal([]byte(`{"query":"confidential acquisition targets","zero_data_retention":true}`), &decoded); err != nil {
		t.Fatal(err)
	}
	client, rec := recordingClient(t, searchResponse("{}"))
	if _, err := client.CreateSearch(context.Background(), decoded); err != nil {
		t.Fatal(err)
	}
	checkSearchRequest(t, rec, `{"query":"confidential acquisition targets","zero_data_retention":true}`)
	client, rec = recordingClient(t, searchResponse("{}"))
	if _, err := client.CreateSearch(context.Background(), SearchParams{Query: "q", ZeroDataRetention: Ptr(false), Storage: &Storage{ExpiresIn: "30d"}}); err != nil {
		t.Fatal(err)
	}
	checkSearchRequest(t, rec, `{"query":"q","zero_data_retention":false,"storage":{"expires_in":"30d"}}`)
	refusing := refusingClient(t)
	for name, params := range map[string]SearchParams{
		"with storage":        {Query: "q", ZeroDataRetention: Ptr(true), Storage: &Storage{}},
		"with scrape options": {Query: "q", ZeroDataRetention: Ptr(true), ScrapeOptions: &SearchScrapeOptions{}},
	} {
		_, err := refusing.CreateSearch(context.Background(), params)
		expectValidation(t, name, err)
	}
}

// TestNullRowsAndURLsAreErrors: a null or a scalar where the contract has an
// object or a string is an error, not an empty value.
func TestNullRowsAndURLsAreErrors(t *testing.T) {
	for _, body := range []string{`{"links":[null]}`, `{"links":[{}]}`, `{"links":[{"url":1}]}`, `{"people":[1]}`, `{"companies":["x"]}`} {
		if _, err := (Resource{Result: []byte(body)}).SearchResult(); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
	var r Resource
	if err := json.Unmarshal([]byte(`{"id":"map_x","object":"map","urls":["https://a.example",null]}`), &r); err == nil {
		t.Fatal("a null map URL was read as an empty string")
	}
	if err := json.Unmarshal([]byte(`{"id":"map_x","object":"map","urls":["https://a.example"]}`), &r); err != nil || len(r.URLs) != 1 || r.URLs[0] != "https://a.example" {
		t.Fatalf("map URLs were not read: %v %v", err, r.URLs)
	}
	if err := json.Unmarshal([]byte(`{"id":"map_x","object":"map","urls":null}`), &r); err != nil || r.URLs != nil {
		t.Fatalf("null map URLs: %v %v", err, r.URLs)
	}
}
