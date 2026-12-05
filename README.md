# Olostep Go SDK

The Olostep Go SDK is the Go client for the [Olostep API](https://docs.olostep.com). Olostep is a web scraping and search API. With this SDK, you can scrape pages, run batches and crawls, map websites, get answers to research tasks, search the web, and read stored content.

The module needs Go 1.22 or later. It uses only the Go standard library.

## Install

Add the module to your project from the Go module proxy:

```sh
go get github.com/olostep-api/olostep-go@v0.1.0
```

Then import the package:

```go
import olostep "github.com/olostep-api/olostep-go"
```

## Quick start

1. Get an API key from the Olostep dashboard.
2. Put the key in the `OLOSTEP_API_KEY` environment variable.
3. Run this program. It makes one scrape, which uses credits.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	olostep "github.com/olostep-api/olostep-go"
)

func main() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	scrape, err := client.CreateScrape(ctx, olostep.ScrapeParams{
		URLToScrape: "https://example.com",
		Formats:     []string{"markdown"},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(scrape.StatusCode, scrape.Data.ID, len(scrape.Data.Result), "bytes of result")
}
```

Every method that sends a request takes a `context.Context` as its first argument. Two complete programs are in `examples/scrape` and `examples/wait`:

```sh
go run ./examples/scrape
go run ./examples/wait batch_your_existing_id
```

## Configuration

`NewClient` takes a `Config`. A zero value selects the default.

| Field | Default | Meaning |
| --- | --- | --- |
| `APIKey` | The value of `OLOSTEP_API_KEY` | The API key. The client sends it in the `Authorization` header. |
| `BaseURL` | `https://api.olostep.com` | The origin of the API. It must use HTTPS. Plain HTTP is allowed only for a literal loopback IP address, such as `http://127.0.0.1:8080` for a local test server. `http://localhost` is refused, because a host name can resolve to another address. |
| `Timeout` | 90 seconds | The time limit for one HTTP exchange. It includes the time to read the response body. |
| `MaxResponseBytes` | 32 MiB | The size limit for one response body. |
| `Transport` | The transport of the SDK | Your own `http.RoundTripper`, for example for custom TLS or for tests. |

To set the key and the timeout explicitly:

```go
client, err := olostep.NewClient(olostep.Config{
	APIKey:  os.Getenv("MY_OLOSTEP_KEY"),
	Timeout: 2 * time.Minute,
})
if err != nil {
	return err
}
defer client.Close()
```

A `Client` is safe for concurrent use. `Close` releases idle connections. If you print a `Client` or a `Config` with a `fmt` verb, the output does not show the API key. `log/slog` handlers get redacted summaries of a `Config` and an `APIResponse` through their `LogValue` methods: the origin, the limits, the status code, and the body size, never the key, `Data`, `Raw`, or `Headers`. JSON output of a `Config` leaves the API key out, also when the `Config` is a named or an embedded field of your own struct. The other fields marshal normally. For the same reason, JSON cannot set the key in a `Config`: use `OLOSTEP_API_KEY` or set `APIKey` in code. An `APIResponse` marshals to JSON with its data, because the data belongs to you. This works only when you print the value itself. `fmt` cannot call the formatter of an unexported field in your own struct, and `Config` holds the key as a plain string. So do not log a `Config` inside your own structs. A misused verb in a `Printf` call, such as `%p` on a `Config` value or `%w` outside `fmt.Errorf`, makes `fmt` skip every formatter and print the fields. `go vet` reports such calls. The key in `Config` is a plain string that you own, so keep it out of these calls. Keep a `Config` in a named field of your own structs: if you embed it without a name, `fmt` and `log/slog` show only the `Config` summary for the outer struct. JSON output shows `BaseURL` exactly as you set it, so for diagnostics, log the `Config` itself with `log/slog`, which shows only the safe origin.

The client does not follow redirects, and it never retries a request on its own. The default transport never sends a POST, PATCH, PUT, or DELETE request twice. The standard Go transport can send such a mutation again on a reused connection, for example when the mutation has an `Idempotency-Key` header. The transport of the SDK refuses that second attempt before each new attempt starts. Go's HTTP/1.1 transport can still resend an idempotent GET on a reused connection that closed before any response arrived. The HTTP/2 transport of Go can resend a request without this check, so the default transport uses HTTP/1.1 only.

The default transport reads proxy settings from the `HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY` environment variables. It never uses a proxy for plain HTTP or for a loopback IP address, because the proxy would see the API key in clear text. If you set `Config.Transport`, your transport must respect request contexts and must not send a mutation twice.

## Request fields

The JSON names of the request fields are the snake_case names of the REST API. A nil pointer leaves an optional field out. Use `olostep.Ptr(false)` or `olostep.Ptr(int64(0))` to send an explicit zero value. Empty optional strings and nil slices are left out. The search domain filters are an exception: a nil slice is left out, and an empty slice is sent as `[]`.

Some fields accept more than one JSON form. The SDK has a small type for each of them:

- `CustomID` for a batch item: `StringCustomID("a")` or `NumberCustomID(2)`. A string must not be empty. A number has no range limit in the contract. The API returns every custom ID as a string, so `BatchItem.CustomID` is a `string`.
- `CSSSelectors` for a scrape: `DefaultCSSSelectors()`, `NoCSSSelectors()`, or `CSSSelectorList("nav", "footer")`.
- `Webhook` for a batch: a URL string when `Events` is nil, or an object with `url` and `events`.

Raw JSON fields, such as `Screenshot` and `AnswerParams.JSONFormat`, accept each form that the API accepts. For example, `Screenshot` can be `json.RawMessage("true")`.

Before it sends a request, the client checks the limits that the API contract states, and no others:

- URL fields must be absolute URLs that start with `https://` or `http://`, in any letter case, such as `https://example.com` or `HTTPS://example.com`. The client checks the string as you give it and sends it unchanged, so percent-encode spaces and other special characters. The live API also accepts `example.com` without a scheme, but this version of the SDK refuses it on purpose.
- Integer fields must be in their range. Examples are crawl `max_pages` (1 to 2^53-1), search `limit` (1 to 25), and search `scrape_options.timeout` (1 to 60 seconds). The page `limit` of `ListBatchItems` and `ListCrawlPages` can be any integer from -(2^53-1) to 2^53-1, as in the contract.
- A metadata key can have at most 40 characters, and a value at most 500 characters.
- A country code has two letters.
- A resource ID must not be empty, `.`, or `..`. It must not contain `/`, `\`, `?`, `#`, `%`, `;`, or control characters, because a proxy that decodes the path can read them as part of the path.

If a value fails a check, the method returns `ValidationError` and sends nothing.

`SearchParams.FastMode` is not in the OpenAPI contract. It follows the Olostep API reference. The contract lists `Storage` only for batches, as `BatchParams.Storage`. The other `Storage` fields, such as the one of a scrape, follow the API reference.

## Examples

Each example below assumes a `client` and a `ctx`, as in the quick start, and runs inside a function that returns an `error`. The `example_test.go` file has complete versions, and `go test` compiles them.

### Scrapes

```go
scrape, err := client.CreateScrape(ctx, olostep.ScrapeParams{
	URLToScrape:        "https://example.com",
	Formats:            []string{"markdown", "html"},
	RemoveCSSSelectors: olostep.CSSSelectorList("nav", "footer"),
})
if err != nil {
	return err
}
result, err := scrape.Data.ScrapeResult()
if err != nil {
	return err
}
if result.MarkdownContent != nil {
	fmt.Println(len(*result.MarkdownContent), "bytes of Markdown")
}
again, err := client.GetScrape(ctx, scrape.Data.ID)
if err != nil {
	return err
}
fmt.Println(again.Data.ID)
```

`ScrapeResult` decodes the result object of a scrape. A format that the request did not ask for is nil. If the result is not a JSON object, or a text field is not a string or null, `ScrapeResult` returns `DecodeError`. `LinksOnPage` and `PageMetadata` stay raw JSON, and the client does not check them. The error message does not show the result.

### Batches

```go
batch, err := client.CreateBatch(ctx, olostep.BatchParams{
	Items: []olostep.BatchInputItem{
		{URL: "https://example.com", CustomID: olostep.StringCustomID("home")},
		{URL: "https://example.org", CustomID: olostep.NumberCustomID(2)},
	},
	Webhook: &olostep.Webhook{
		URL:    "https://hooks.example.com/olostep",
		Events: []string{olostep.WebhookBatchCompleted},
	},
})
if err != nil {
	return err
}
status, err := client.GetBatch(ctx, batch.Data.ID)
if err != nil {
	return err
}
fmt.Println(status.Data.Status)
canceled, err := client.CancelBatch(ctx, batch.Data.ID)
if err != nil {
	return err
}
fmt.Println(canceled.Data.CanceledCount, "of", canceled.Data.TotalCount, "items canceled")
```

`CancelBatch` cancels the queued items. Items that are already running can still finish. `UpdateBatch` changes the metadata of a batch. An empty string value deletes a key. `ListBatchItems` reads one page of finished items. To read all items, see [Pagination and polling](#pagination-and-polling).

### Crawls

```go
crawl, err := client.CreateCrawl(ctx, olostep.CrawlParams{
	StartURL: "https://example.com",
	MaxPages: olostep.Ptr(int64(50)),
	Timeout:  olostep.Ptr(int64(600)), // seconds
})
if err != nil {
	return err
}
status, err := client.GetCrawl(ctx, crawl.Data.ID)
if err != nil {
	return err
}
fmt.Println(status.Data.Status)
```

`ListCrawlPages` reads one page of the pages that the crawl finished.

### Maps

```go
siteMap, err := client.CreateMap(ctx, olostep.MapParams{URL: "https://example.com"})
if err != nil {
	return err
}
fmt.Println(len(siteMap.Data.URLs), "URLs")
```

If `siteMap.Data.Cursor` is not nil, send it in `MapParams.Cursor` to get more URLs.

### Answers

```go
answer, err := client.CreateAnswer(ctx, olostep.AnswerParams{
	Task:       "What is the main topic of example.com?",
	JSONFormat: json.RawMessage(`{"topic": "string"}`),
})
if err != nil {
	return err
}
fmt.Println(answer.Data.ID, len(answer.Data.Result), "bytes of result")
```

### Searches

```go
search, err := client.CreateSearch(ctx, olostep.SearchParams{
	Query: "web scraping APIs",
	Limit: olostep.Ptr(int64(5)),
})
if err != nil {
	return err
}
result, err := search.Data.SearchResult()
if err != nil {
	return err
}
if result != nil {
	fmt.Println(len(result.Links))
}
```

A web search needs a query, also with `AnySearchCategory()`. A people or companies search needs a query, filters, or both:

```go
people, err := client.CreateSearch(ctx, olostep.SearchParams{
	Category: olostep.PeopleSearchCategory(&olostep.PeopleSearchParameters{
		JobTitle: olostep.Ptr("Engineer"),
	}),
})
if err != nil {
	return err
}
fmt.Println(people.Data.ID)
```

`SearchResult` returns the links, the people, the companies, and the filters that the server used. Each row keeps all of its JSON fields.

Keep the response of a people or companies search. `GetSearch` can read a web search again, but for a people or companies search the API returns 404, and `GetSearch` returns `APIError`. A people or companies search without a query comes back with `"query": ""`.

Set `ZeroDataRetention: olostep.Ptr(true)` to ask the API not to store the search result. The result comes back inline, and the API keeps only the search ID, the creation time, and a redacted query. The API refuses it together with `Storage` or `ScrapeOptions`, so the client refuses that combination before it sends anything. `SearchParams`, with its category, survives a JSON round trip, for example through a job queue.

### Retrieve

```go
content, err := client.Retrieve(ctx, olostep.RetrieveParams{
	RetrieveID: scrape.Data.RetrieveID,
	Formats:    []string{"markdown"},
})
if err != nil {
	return err
}
if content.Data.MarkdownContent != nil {
	fmt.Println(len(*content.Data.MarkdownContent), "bytes of Markdown")
}
```

A Retrieve response can omit the `success` field. If the field is present with a value other than `true`, `Retrieve` returns `DecodeError`.

### Raw requests

Use `RawRequest` for JSON endpoints and fields that the typed methods do not cover. It reads the whole response body, so it does not suit streams such as server-sent events. This example reads the credits of your account:

```go
response, err := client.RawRequest(ctx, http.MethodGet, "/user/credits/info", nil, nil, nil)
if err != nil {
	return err
}
fmt.Println(response.StatusCode, len(response.Raw), "bytes")
```

The path is a route that you control. It must be an absolute path on the configured origin. Send the query in the `url.Values` argument. `RawRequest` refuses absolute URLs, network-path references, dot segments (also when they are percent-encoded), a body on a HEAD request, and the headers `Authorization`, `Proxy-Authorization`, and `Host`. It does not check the IDs inside the path, as the typed methods do. Do not build a raw path from an ID that a typed method refuses.

For any 2xx status, an empty response body gives an empty `Raw` and an empty `Data`. A body that is not empty must be one JSON value, such as an object, an array, or `null`. If it is not, `RawRequest` returns `DecodeError`.

## Responses

`APIResponse[T]` has four fields. `Data` is the typed view, `Raw` is the complete JSON body, `StatusCode` is the HTTP status, and `Headers` are the response headers. Fields that the SDK does not model stay in `Raw`. A typed field comes only from its exact key. If the body has a key that differs from a modeled key only in letter case, such as `ID` next to `id`, the method returns `DecodeError`.

`Resource` is a partial model. It keeps `result` as raw JSON and `status` as a string. A typed method needs a JSON object that has each field that the API contract requires for that operation, with the JSON type of the contract. For example, a batch response needs the strings `id`, `object`, and `status`, the number `created`, and the integers `total_urls` and `completed_urls`. Each batch item needs the strings `custom_id`, `retrieve_id`, and `url`, and each crawl page needs `id`, `retrieve_id`, and `url`. A batch response can have an `error` object when some results could not be written to storage. `Resource.Error` holds it, and the object needs the strings `type` and `message`. If a required field is missing, null, or of another type, or if the body is empty, the method returns `DecodeError`. This rule applies to every status code, also to 204. A number written as a string, such as `"2"`, is not a number.

Counts such as `total_urls` and `credits_consumed` use `json.Number`. Call `olostep.ExactInt64` to get a whole number. It accepts every way to write one, such as `3`, `3.0`, and `3e0`, and it refuses fractions. `json.Number.Int64` refuses `3.0` and `3e0`. Call `Float64` for a value that can have a fraction.

## Errors

Use `errors.As` to find the error type:

| Type | Cause |
| --- | --- |
| `ValidationError` | The client refused the configuration or the request before it sent anything. |
| `APIError` | The API returned a status outside 200 to 299. |
| `TransportError` | The HTTP exchange failed, for example because the connection closed or the time limit ended. |
| `DecodeError` | The SDK found a problem in the JSON of a 2xx response or a scrape result. `Field` names the field when the SDK can identify it. |
| `ResponseLimitError` | The response body was larger than `MaxResponseBytes`. `StatusCode` is the status that the client received, which can be an error status. |
| `WaitTimeoutError` | `MaxWait` ended before the job completed. |
| `UnexpectedJobStateError` | A job had a status other than `completed` or `in_progress`. `LastResponse()` returns that status response. |
| `PaginationError` | A page walk stopped before the last page. |

Use `errors.Is(err, context.Canceled)` or `errors.Is(err, context.DeadlineExceeded)` for cancellation. `IsTimeout` reports any timeout.

`DecodeError.Field` holds a JSON name from the SDK, such as `total_urls`. For a nested field, it can hold a path of JSON names. The message includes the field when the SDK can identify it. For a problem with the whole body, `Field` is empty.

Error messages never contain the API key, the request URL, the response body, the response headers, or text from the server. This is also true for every verb of `fmt`, such as `%v`, `%+v`, `%#v`, `%s`, and `%q`. The same rule applies when you print an `APIResponse`, a `Config`, or a `Client`: the output shows status codes and sizes, not bodies, keys, or rejected URLs. These rules cover values that you print directly. `fmt` cannot call the formatter of an unexported field in your own struct, so do not keep a `Config` or an `APIResponse` there and log the struct. `APIError.RawBody()` and `DecodeError.RawBody()` return the body. `errors.Unwrap` returns the underlying error. For a `TransportError`, that is `context.Canceled`, `context.DeadlineExceeded`, or an error that names only the kind of failure, such as a failed DNS lookup or connection. That error reports a timeout through `net.Error`, so `IsTimeout` works. It never holds the request URL or text from the server or from a custom transport. The body can contain sensitive data, so do not log it. If a `Printf` call misuses a verb, such as `%w` outside `fmt.Errorf`, `fmt` skips the formatters and prints the fields. `go vet` reports such calls. The errors keep their body and their underlying error behind a pointer, so that output shows only an address for them, but it shows public fields such as `Headers`.

If a POST, PATCH, PUT, or DELETE request ends with `TransportError`, `DecodeError`, or `ResponseLimitError`, the API can have received and run it. `DecodeError` means that the client received a 2xx status, but a gateway can also send one without forwarding the request. `ResponseLimitError` can come with any status. The client does not send it again. Before you send it again, read the state of the job.

## Pagination and polling

`WaitForBatch` and `WaitForCrawl` read a job until it completes. They take an existing ID and a `WaitOptions` with a positive `MaxWait` and `PollInterval`. They send only GET requests. They continue on `in_progress`, return on `completed`, and stop with `UnexpectedJobStateError` on any other status. Its `LastResponse()` holds the job as the API returned it, for example with the `Error` of a failed batch, so you do not need another request to read it. `MaxWait` also limits a GET request that is in progress. When the wait ends, the job continues on the server.

```go
wait := olostep.WaitOptions{MaxWait: 10 * time.Minute, PollInterval: 5 * time.Second}
if _, err := client.WaitForBatch(ctx, batch.Data.ID, wait); err != nil {
	return err
}
err := client.ForEachBatchPage(ctx, batch.Data.ID, olostep.BatchItemsParams{}, olostep.PaginationOptions{},
	func(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
		for _, item := range page.Data.Items {
			fmt.Println(item.CustomID, item.RetrieveID)
		}
		return nil
	})
if err != nil {
	return err
}

// The walk above returns only completed items. Count failures with the failed filter.
failed := 0
failedOnly := olostep.BatchItemsParams{Status: olostep.BatchItemFailed}
err = client.ForEachBatchPage(ctx, batch.Data.ID, failedOnly, olostep.PaginationOptions{},
	func(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
		failed += len(page.Data.Items)
		return nil
	})
if err != nil {
	return err
}
fmt.Println(failed, "failed items")
```

`ForEachBatchPage` and `ForEachCrawlPage` call your function once for each page. They read at most `PaginationOptions.MaxPages` pages, or 100 pages when the value is zero. A page without a cursor, or with a null cursor, is the last page. A cursor of `0` is valid, except on a batch items page without items, which is the last page. If your function returns an error, the walk stops and returns that error. The walk reads the next cursor before it calls your function, so your function cannot change the walk.

The cursors follow the API contract. A batch items cursor is an integer, and a crawl pages cursor is a number. A whole number in any JSON form, such as `2`, `2.0`, or `2e0`, goes back to the API as `2`. The walk stops with `PaginationError` when a cursor is repeated, when the page budget ends, or when a cursor is a fraction or is outside -(2^53-1) to 2^53-1. In the last case, your function still receives the page, and then the walk stops without another request. When the budget ends, `PaginationError.NextCursor` holds the cursor to continue from. A batch items page with a fractional or string number, and a crawl pages page with a string number, give `DecodeError`.

A walk reads the results that exist at that time. It does not wait for an active job, so wait for the job first. Without a status filter, a batch walk in practice returns only the items that completed, as with `BatchItemCompleted`. To count or read failed items, walk again with `Status: olostep.BatchItemFailed`. A filter with no match returns `items: []` and `cursor: 0`. The walk delivers that page once and stops without an error. On a page with items, a cursor of `0` continues the walk. A page without items but with another cursor also continues, and the repeated-cursor and page-budget checks still apply. A restarted walk can read an item again, so make your processing safe to repeat.

## Known limitations

- The typed models are partial. The SDK does not model the scrape `metadata` field or the batch `screen_size` field. It has no typed methods for schedules, monitors, files, feedback, or account credits. Use `RawRequest` for them. To cancel a batch, use `CancelBatch`, as in the batch example.
- `SearchParams.FastMode` and the `Storage` fields of scrapes, crawls, maps, answers, and searches are not in the OpenAPI contract. They follow the Olostep API reference. Only batch `Storage` is in the contract.
- The client checks the required response fields of the body, of each batch item, of each crawl page, and of the batch `error` object. It does not check the fields of each search link, because `SearchResult` decodes them later.
- The client does not check enum values, such as output formats or webhook events. The API checks them.
- `NumberCustomID` takes whole numbers. A `CustomID` decoded from JSON can also hold a fraction or a larger number.
- The `fmt` redaction covers values that you print directly. It cannot cover a `Config` or an `APIResponse` in an unexported field of your own struct.
- URL fields accept only `https://` and `http://` URLs, exactly as sent. The live API also accepts some other forms, such as `example.com`.
- The client refuses resource IDs that contain `/`, `\`, `?`, `#`, `%`, or `;`. The API contract does not define the characters of an ID.
- `GetSearch` returns 404 for people and companies searches. Their results come only in the response of `CreateSearch`.
- The default transport uses HTTP/1.1 only, so that it can refuse a second attempt of a mutation. A transport that you set in `Config.Transport` is not checked.
- `WaitForBatch` and `WaitForCrawl` never cancel a job. When they stop, the job continues.

## Development

Run these checks from the repository root:

```sh
gofmt -l .
go vet ./...
go test -race ./...
GOARCH=386 go test ./...
```

The last command runs the tests as a 32-bit program, so that the module also builds and works on 32-bit platforms.

The tests use fake transports, a local HTTP server, and saved files in `testdata/`. They never call the live API. `testdata/wire-cases.json` holds a request and a response for each typed operation. `testdata/openapi-2026-12-04.json` is a copy of the live OpenAPI contract, and a test checks the saved responses against it.

## Versioning

This SDK uses semantic versioning. Versions 0.x can change the public API in a minor release, such as 0.2.0. Pin the version in your `go.mod` file. `olostep.Version` holds the version, and the client sends it in the `User-Agent` header as `olostep-go/0.1.0`.

## License

MIT. See [LICENSE](LICENSE).
