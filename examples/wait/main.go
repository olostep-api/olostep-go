// Command wait waits for an existing batch, prints its completed items, and
// counts its failed items.
// It only reads the batch: it never creates or resubmits a job.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	olostep "github.com/olostep-api/olostep-go"
)

const (
	usage        = "usage: go run ./examples/wait BATCH_ID"
	exitUsage    = 2
	totalTimeout = 3 * time.Minute
	waitBudget   = 2 * time.Minute
	pollInterval = 2 * time.Second
	pageSize     = 100
	maxPages     = 100
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(batchID string) error {
	client, err := olostep.NewClient(olostep.Config{})
	if err != nil {
		return err
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), totalTimeout)
	defer cancel()
	if _, err := client.WaitForBatch(ctx, batchID, olostep.WaitOptions{MaxWait: waitBudget, PollInterval: pollInterval}); err != nil {
		return err
	}
	params := olostep.BatchItemsParams{Limit: olostep.Ptr(int64(pageSize))}
	options := olostep.PaginationOptions{MaxPages: maxPages}
	if err := client.ForEachBatchPage(ctx, batchID, params, options, printItems); err != nil {
		return err
	}
	// Without a status filter, the API returns only the completed items.
	// Failed items appear only with the failed filter, so count them here.
	failed := 0
	params.Status = olostep.BatchItemFailed
	err = client.ForEachBatchPage(ctx, batchID, params, options, func(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
		failed += len(page.Data.Items)
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("%d failed items\n", failed)
	return nil
}

func printItems(page *olostep.APIResponse[olostep.BatchItemsPage]) error {
	for _, item := range page.Data.Items {
		fmt.Printf("%s\t%s\n", item.CustomID, item.RetrieveID)
	}
	return nil
}
