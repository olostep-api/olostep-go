package olostep

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Job statuses that WaitForBatch and WaitForCrawl act on. Any other status
// stops the wait with UnexpectedJobStateError.
const (
	StatusCompleted  = "completed"
	StatusInProgress = "in_progress"
)

// DefaultMaxPages is the page budget of ForEachBatchPage and ForEachCrawlPage
// when PaginationOptions.MaxPages is zero.
const DefaultMaxPages = 100

// WaitOptions are local limits for waiting on a job. Both values must be
// positive. They do not change how long the job runs on the server.
type WaitOptions struct {
	// MaxWait bounds the whole wait, including an HTTP request in progress.
	MaxWait time.Duration
	// PollInterval is the pause between two status reads.
	PollInterval time.Duration
}

func waitJob(ctx context.Context, id string, o WaitOptions, get func(context.Context, string) (*APIResponse[Resource], error)) (*APIResponse[Resource], error) {
	if ctx == nil || o.MaxWait <= 0 || o.PollInterval <= 0 {
		return nil, invalid("context and positive wait budget/poll interval are required")
	}
	if err := checkID(id); err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, o.MaxWait)
	defer cancel()
	for {
		response, err := get(waitCtx, id)
		if err != nil {
			return nil, waitError(ctx, waitCtx, id, err)
		}
		switch response.Data.Status {
		case StatusCompleted:
			return response, nil
		case StatusInProgress:
		default:
			return nil, &UnexpectedJobStateError{JobID: id, Status: response.Data.Status, response: response}
		}
		if err := pause(ctx, waitCtx, id, o.PollInterval); err != nil {
			return nil, err
		}
	}
}

// waitError tells the caller's cancellation apart from the end of the wait
// budget. It remaps only errors that a context caused. Every other error,
// such as ValidationError, APIError, or DecodeError, comes back unchanged.
func waitError(ctx, waitCtx context.Context, id string, err error) error {
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if ctx.Err() != nil {
		return transportError(ctx.Err())
	}
	if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		return &WaitTimeoutError{id}
	}
	return err
}

func pause(ctx, waitCtx context.Context, id string, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return transportError(ctx.Err())
		}
		return &WaitTimeoutError{id}
	case <-timer.C:
		return nil
	}
}

// WaitForBatch reads the batch until it is completed, MaxWait runs out, or
// ctx ends. It sends only GET requests and never cancels the batch.
func (c *Client) WaitForBatch(ctx context.Context, id string, o WaitOptions) (*APIResponse[Resource], error) {
	return waitJob(ctx, id, o, c.GetBatch)
}

// WaitForCrawl reads the crawl until it is completed, MaxWait runs out, or
// ctx ends. It sends only GET requests and never cancels the crawl.
func (c *Client) WaitForCrawl(ctx context.Context, id string, o WaitOptions) (*APIResponse[Resource], error) {
	return waitJob(ctx, id, o, c.GetCrawl)
}

// PaginationOptions limit a page walk.
type PaginationOptions struct {
	// MaxPages is the most pages to read. Zero selects DefaultMaxPages.
	MaxPages int
}

func pageBudget(o PaginationOptions) (int, error) {
	if o.MaxPages == 0 {
		return DefaultMaxPages, nil
	}
	if o.MaxPages < 0 {
		return 0, invalid("max pages must be positive")
	}
	return o.MaxPages, nil
}

// pageWalk reads pages from a start cursor. fetch reads one page; cursorOf
// returns a copy of the page's next cursor, read before the visitor runs, so
// a visitor that changes the page cannot change the walk. A cursor that the
// walk cannot use stops it after the visitor has seen the page.
type pageWalk[P any] struct {
	fetch    func(context.Context, *int64) (*APIResponse[P], error)
	cursorOf func(P) (*int64, error)
}

func (w pageWalk[P]) run(ctx context.Context, start *int64, o PaginationOptions, visit func(*APIResponse[P]) error) error {
	budget, err := pageBudget(o)
	if err != nil {
		return err
	}
	if visit == nil {
		return invalid("page visitor is required")
	}
	cursor := copyCursor(start)
	seen := map[int64]bool{}
	if cursor != nil {
		seen[*cursor] = true
	}
	for page := 0; page < budget; page++ {
		response, err := w.fetch(ctx, copyCursor(cursor))
		if err != nil {
			return err
		}
		next, cursorErr := w.cursorOf(response.Data)
		if err := visit(response); err != nil {
			return err
		}
		if cursorErr != nil {
			return cursorErr
		}
		if next == nil {
			return nil
		}
		if seen[*next] {
			return &PaginationError{PaginationRepeatedCursor, copyCursor(next)}
		}
		seen[*next] = true
		cursor = next
	}
	return &PaginationError{PaginationBudgetExhausted, copyCursor(cursor)}
}

func copyCursor(cursor *int64) *int64 {
	if cursor == nil {
		return nil
	}
	return Ptr(*cursor)
}

// nextCursor returns a copy of a page's next cursor, if the API accepts it
// back as a query parameter: from -(2^53-1) to 2^53-1.
func nextCursor(cursor *int64) (*int64, error) {
	if cursor == nil {
		return nil, nil
	}
	if !inSafeRange(*cursor) {
		return nil, &PaginationError{Reason: PaginationInvalidCursor}
	}
	return Ptr(*cursor), nil
}

// wholeCursor turns a JSON number cursor, such as 2, 2.0, or 2e0, into an
// exact integer. A fraction or a value out of range stops the walk.
func wholeCursor(number *json.Number) (*int64, error) {
	if number == nil {
		return nil, nil
	}
	value, whole := ExactInt64(*number)
	if !whole {
		return nil, &PaginationError{Reason: PaginationInvalidCursor}
	}
	return nextCursor(&value)
}

// ForEachBatchPage walks the pages of finished batch items that exist now.
// It does not wait for the batch to complete; call WaitForBatch first for a
// stable walk. An error from visit stops the walk and is returned. A page
// without a cursor, a page with a null cursor, and a page without items
// whose cursor is 0 are the last page; visit receives each of them once. If a page has
// a cursor that the API cannot accept back, visit still receives the page,
// and then the walk stops with PaginationInvalidCursor.
func (c *Client) ForEachBatchPage(ctx context.Context, id string, p BatchItemsParams, o PaginationOptions, visit func(*APIResponse[BatchItemsPage]) error) error {
	walk := pageWalk[BatchItemsPage]{
		fetch: func(ctx context.Context, cursor *int64) (*APIResponse[BatchItemsPage], error) {
			p.Cursor = cursor
			return c.ListBatchItems(ctx, id, p)
		},
		cursorOf: func(page BatchItemsPage) (*int64, error) {
			// A filter with no match returns items [] and cursor 0. That page
			// ends the walk. On a page with items, 0 is a valid cursor, and an
			// empty page with another cursor continues to it.
			if len(page.Items) == 0 && page.Cursor != nil && *page.Cursor == 0 {
				return nil, nil
			}
			return nextCursor(page.Cursor)
		},
	}
	return walk.run(ctx, p.Cursor, o, visit)
}

// ForEachCrawlPage walks the finished crawl pages that exist now, with the
// same budget, repeated-cursor, and visitor rules as ForEachBatchPage. A
// page without a cursor, or with a null cursor, is the last page. Unlike a
// batch walk, a crawl walk has no empty-page rule: cursor 0 continues the
// walk on every page.
func (c *Client) ForEachCrawlPage(ctx context.Context, id string, p CrawlPagesParams, o PaginationOptions, visit func(*APIResponse[CrawlPagesPage]) error) error {
	walk := pageWalk[CrawlPagesPage]{
		fetch: func(ctx context.Context, cursor *int64) (*APIResponse[CrawlPagesPage], error) {
			p.Cursor = cursor
			return c.ListCrawlPages(ctx, id, p)
		},
		cursorOf: func(page CrawlPagesPage) (*int64, error) { return wholeCursor(page.Cursor) },
	}
	return walk.run(ctx, p.Cursor, o, visit)
}
