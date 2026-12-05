// Command scrape sends one scrape request and prints the Markdown result.
// It reads the API key from OLOSTEP_API_KEY and makes one billable request.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	olostep "github.com/olostep-api/olostep-go"
)

const requestTimeout = 45 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		return err
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	response, err := client.CreateScrape(ctx, olostep.ScrapeParams{
		URLToScrape: "https://example.com",
		Formats:     []string{"markdown"},
	})
	if err != nil {
		return err
	}

	result, err := response.Data.ScrapeResult()
	if err != nil {
		return err
	}
	var markdown string
	if result.MarkdownContent != nil {
		markdown = *result.MarkdownContent
	}
	fmt.Printf("Scrape %s (HTTP %d): %d bytes of Markdown\n", response.Data.ID, response.StatusCode, len(markdown))
	return nil
}
