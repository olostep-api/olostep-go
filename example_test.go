package olostep_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	olostep "github.com/olostep-api/olostep-go"
)

// These examples compile with the tests, but they do not run, because they
// call the live API.

func ExampleNewClient() {
	// NewClient reads the API key from OLOSTEP_API_KEY when Config.APIKey is empty.
	client, err := olostep.NewClient(olostep.Config{Timeout: 60 * time.Second})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
}

func ExampleClient_CreateScrape() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.CreateScrape(context.Background(), olostep.ScrapeParams{
		URLToScrape:        "https://example.com",
		Formats:            []string{"markdown"},
		RemoveCSSSelectors: olostep.CSSSelectorList("nav", "footer"),
	})
	if err != nil {
		log.Fatal(err)
	}
	result, err := response.Data.ScrapeResult()
	if err != nil {
		log.Fatal(err)
	}
	if result.MarkdownContent != nil {
		fmt.Println(response.StatusCode, response.Data.ID, len(*result.MarkdownContent), "bytes of Markdown")
	}
}

func ExampleClient_CreateBatch() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()

	batch, err := client.CreateBatch(ctx, olostep.BatchParams{
		Items: []olostep.BatchInputItem{
			{URL: "https://example.com", CustomID: olostep.StringCustomID("home")},
			{URL: "https://example.org", CustomID: olostep.NumberCustomID(2)},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	wait := olostep.WaitOptions{MaxWait: 10 * time.Minute, PollInterval: 5 * time.Second}
	if _, err := client.WaitForBatch(ctx, batch.Data.ID, wait); err != nil {
		log.Fatal(err)
	}
	err = client.ForEachBatchPage(ctx, batch.Data.ID, olostep.BatchItemsParams{}, olostep.PaginationOptions{},
		func(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
			for _, item := range page.Data.Items {
				fmt.Println(item.CustomID, item.RetrieveID)
			}
			return nil
		})
	if err != nil {
		log.Fatal(err)
	}
	// Without a status filter, the API returns only the completed items.
	// Count the failed items with the failed filter.
	failed := 0
	failedOnly := olostep.BatchItemsParams{Status: olostep.BatchItemFailed}
	err = client.ForEachBatchPage(ctx, batch.Data.ID, failedOnly, olostep.PaginationOptions{},
		func(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
			failed += len(page.Data.Items)
			return nil
		})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(failed, "failed items")
}

func ExampleClient_CreateCrawl() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()

	crawl, err := client.CreateCrawl(ctx, olostep.CrawlParams{
		StartURL: "https://example.com",
		MaxPages: olostep.Ptr(int64(10)),
	})
	if err != nil {
		log.Fatal(err)
	}
	wait := olostep.WaitOptions{MaxWait: 10 * time.Minute, PollInterval: 5 * time.Second}
	if _, err := client.WaitForCrawl(ctx, crawl.Data.ID, wait); err != nil {
		log.Fatal(err)
	}
	err = client.ForEachCrawlPage(ctx, crawl.Data.ID, olostep.CrawlPagesParams{}, olostep.PaginationOptions{},
		func(page *olostep.APIResponse[olostep.CrawlPagesPage]) error {
			for _, p := range page.Data.Pages {
				fmt.Println(p.URL, p.RetrieveID)
			}
			return nil
		})
	if err != nil {
		log.Fatal(err)
	}
}

func ExampleClient_CreateMap() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.CreateMap(context.Background(), olostep.MapParams{URL: "https://example.com"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(response.Data.URLs), "URLs")
}

func ExampleClient_CreateAnswer() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.CreateAnswer(context.Background(), olostep.AnswerParams{
		Task:       "What is the main topic of example.com?",
		JSONFormat: json.RawMessage(`{"topic": "string"}`),
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(response.StatusCode, response.Data.ID, len(response.Data.Result), "bytes of result")
}

func ExampleClient_CreateSearch() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.CreateSearch(context.Background(), olostep.SearchParams{
		Query: "web scraping APIs",
		Limit: olostep.Ptr(int64(5)),
	})
	if err != nil {
		log.Fatal(err)
	}
	result, err := response.Data.SearchResult()
	if err != nil {
		log.Fatal(err)
	}
	if result != nil {
		fmt.Println(len(result.Links), "links")
	}
}

func ExampleClient_Retrieve() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.Retrieve(context.Background(), olostep.RetrieveParams{
		RetrieveID: "your_retrieve_id",
		Formats:    []string{"markdown"},
	})
	if err != nil {
		log.Fatal(err)
	}
	if response.Data.MarkdownContent != nil {
		fmt.Println(len(*response.Data.MarkdownContent), "bytes of Markdown")
	}
}

func ExampleClient_CancelBatch() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	response, err := client.CancelBatch(context.Background(), "your_batch_id")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(response.Data.CanceledCount, "of", response.Data.TotalCount, "items canceled")
}

func ExampleClient_RawRequest() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	// The caller controls this route. Use it for operations that have no
	// typed method, such as account credits.
	response, err := client.RawRequest(context.Background(), http.MethodGet, "/user/credits/info", nil, nil, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(response.StatusCode, len(response.Raw), "bytes")
}

func ExampleAPIError() {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	_, err = client.GetBatch(context.Background(), "your_batch_id")
	var apiErr *olostep.APIError
	if errors.As(err, &apiErr) {
		// The message never contains the response body. Read it on purpose.
		fmt.Println(apiErr.StatusCode, apiErr.Headers.Get("Retry-After"), len(apiErr.RawBody()))
	}
}

func ExampleExactInt64() {
	value, whole := olostep.ExactInt64(json.Number("2.0"))
	fmt.Println(value, whole)
	// Output: 2 true
}
