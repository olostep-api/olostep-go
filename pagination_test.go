package olostep

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func visitAll[P any](*APIResponse[P]) error { return nil }

func TestBoundedPaginationZeroRepeatedAndMaximum(t *testing.T) {
	t.Run("zero_is_valid", func(t *testing.T) {
		c, rec := recordingClient(t, batchPage(`"cursor":0`), batchPage(`"cursor":2`), batchPage(""))
		seen := 0
		err := c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{}, PaginationOptions{MaxPages: 3}, func(r *APIResponse[BatchItemsPage]) error { seen++; return nil })
		if err != nil || seen != 3 || !reflect.DeepEqual(rec.query("cursor"), []string{"", "0", "2"}) {
			t.Fatalf("zero cursor lost: %v %d %v", err, seen, rec.query("cursor"))
		}
	})
	t.Run("repeated", func(t *testing.T) {
		c, rec := recordingClient(t, crawlPage(`"cursor":0`))
		err := c.ForEachCrawlPage(context.Background(), "crawl_x", CrawlPagesParams{}, PaginationOptions{MaxPages: 10}, visitAll[CrawlPagesPage])
		var stop *PaginationError
		if !errors.As(err, &stop) || stop.Reason != PaginationRepeatedCursor || rec.count() != 2 {
			t.Fatal("repeated cursor loop")
		}
	})
	t.Run("budget", func(t *testing.T) {
		c, _ := recordingClient(t, batchPage(`"cursor":0`))
		err := c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{}, PaginationOptions{MaxPages: 1}, visitAll[BatchItemsPage])
		var stop *PaginationError
		if !errors.As(err, &stop) || stop.Reason != PaginationBudgetExhausted || stop.NextCursor == nil || *stop.NextCursor != 0 {
			t.Fatal("page budget or checkpoint lost")
		}
	})
}

// batchPage is a batch items page with one item, the required fields, and
// extra JSON. A page with items keeps cursor 0 as a continuation.
func batchPage(extra string) string {
	page := `{"id":"batch_x","object":"batch","status":"completed","items":[{"custom_id":"a","retrieve_id":"r","url":"u"}],"items_count":1`
	if extra != "" {
		page += "," + extra
	}
	return page + "}"
}

// crawlPage is a crawl pages page with the required fields and extra JSON.
func crawlPage(extra string) string {
	page := `{"object":"crawl","status":"completed","pages_count":0,"pages":[]`
	if extra != "" {
		page += "," + extra
	}
	return page + "}"
}

func TestVisitorCannotChangeTheWalk(t *testing.T) {
	c, rec := recordingClient(t, batchPage(`"cursor":5`), batchPage(""))
	err := c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{}, PaginationOptions{}, func(r *APIResponse[BatchItemsPage]) error {
		if r.Data.Cursor != nil {
			*r.Data.Cursor = 99
		}
		r.Data.Cursor = nil
		return nil
	})
	if err != nil || !reflect.DeepEqual(rec.query("cursor"), []string{"", "5"}) {
		t.Fatalf("walk followed the visitor's change: %v (%v)", rec.query("cursor"), err)
	}
}

// TestCursorsFollowTheSpecTypes covers both walkers: whole numbers in any
// JSON form are sent back exactly, the end of pages stops the walk, and
// fractions, strings, and values outside the query range are refused.
func TestCursorsFollowTheSpecTypes(t *testing.T) {
	type walk func(*Client) error
	batches := func(c *Client) error {
		return c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{}, PaginationOptions{}, visitAll[BatchItemsPage])
	}
	crawls := func(c *Client) error {
		return c.ForEachCrawlPage(context.Background(), "crawl_x", CrawlPagesParams{}, PaginationOptions{}, visitAll[CrawlPagesPage])
	}
	walkers := map[string]struct {
		page func(string) string
		walk walk
	}{"batch items": {batchPage, batches}, "crawl pages": {crawlPage, crawls}}
	for name, w := range walkers {
		t.Run(name, func(t *testing.T) {
			for cursor, sent := range map[string]string{
				"2": "2", "2.0": "2", "2e0": "2", "20e-1": "2", "0.0": "0", "-0": "0",
				"9007199254740991": "9007199254740991", "9007199254740991.0": "9007199254740991",
				"-9007199254740991": "-9007199254740991",
			} {
				c, rec := recordingClient(t, w.page(`"cursor":`+cursor), w.page(""))
				if err := w.walk(c); err != nil {
					t.Errorf("cursor %s: %v", cursor, err)
				}
				if got := rec.query("cursor"); !reflect.DeepEqual(got, []string{"", sent}) {
					t.Errorf("cursor %s sent as %v", cursor, got)
				}
			}
			for _, end := range []string{"", `"cursor":null`} {
				c, rec := recordingClient(t, w.page(end))
				if err := w.walk(c); err != nil || rec.count() != 1 {
					t.Errorf("end of pages %q: %v", end, err)
				}
			}
			for _, cursor := range []string{"9007199254740992", "-9007199254740992", "1e300", "2.0000000000000001"} {
				c, rec := recordingClient(t, w.page(`"cursor":`+cursor))
				err := w.walk(c)
				var stop *PaginationError
				var decodeErr *DecodeError
				if !errors.As(err, &stop) && !errors.As(err, &decodeErr) {
					t.Errorf("cursor %s accepted: %v", cursor, err)
				}
				if rec.count() != 1 {
					t.Errorf("cursor %s was sent", cursor)
				}
			}
			c, _ := recordingClient(t, w.page(`"cursor":"2"`))
			var decodeErr *DecodeError
			if err := w.walk(c); !errors.As(err, &decodeErr) {
				t.Errorf("string cursor accepted: %v", err)
			}
		})
	}
}

func TestPageNumbersFollowTheSpecTypes(t *testing.T) {
	c, _ := recordingClient(t, `{"id":"b","object":"batch","status":"completed","items":[{"custom_id":"7","retrieve_id":"r","url":"u"}],"items_count":1.0,"cursor":3e0}`)
	r, err := c.ListBatchItems(context.Background(), "batch_x", BatchItemsParams{})
	if err != nil || *r.Data.ItemsCount != 1 || *r.Data.Cursor != 3 {
		t.Fatalf("whole numbers refused: %+v (%v)", r, err)
	}
	expectEqual(t, "custom_id", r.Data.Items[0].CustomID, "7")
	for _, body := range []string{
		`{"id":"b","object":"batch","status":"completed","items":[],"items_count":2.5}`,
		`{"id":"b","object":"batch","status":"completed","items":[],"items_count":"2"}`,
		`{"id":"b","object":"batch","status":"completed","items":[],"items_count":1,"cursor":0.5}`,
	} {
		c, _ := recordingClient(t, body)
		var decodeErr *DecodeError
		if _, err := c.ListBatchItems(context.Background(), "batch_x", BatchItemsParams{}); !errors.As(err, &decodeErr) {
			t.Errorf("batch items %s accepted: %v", body, err)
		}
	}
	c, _ = recordingClient(t, crawlPage(`"cursor":2.5`))
	page, err := c.ListCrawlPages(context.Background(), "crawl_x", CrawlPagesParams{})
	if err != nil || page.Data.Cursor.String() != "2.5" {
		t.Fatalf("a number cursor is valid for crawl pages: %v", err)
	}
	err = c.ForEachCrawlPage(context.Background(), "crawl_x", CrawlPagesParams{}, PaginationOptions{}, visitAll[CrawlPagesPage])
	var stop *PaginationError
	if !errors.As(err, &stop) || stop.Reason != PaginationInvalidCursor {
		t.Fatalf("fractional crawl cursor followed: %v", err)
	}
	c, _ = recordingClient(t, `{"object":"crawl","status":"completed","pages_count":"1","pages":[]}`)
	var decodeErr *DecodeError
	if _, err := c.ListCrawlPages(context.Background(), "crawl_x", CrawlPagesParams{}); !errors.As(err, &decodeErr) {
		t.Fatalf("string pages_count accepted: %v", err)
	}
}

// TestResponseCustomIDIsARequiredString: the API returns every custom_id
// as a string, also for a request custom_id of 7 and for generated IDs.
func TestResponseCustomIDIsARequiredString(t *testing.T) {
	item := func(customID string) string {
		return `{"id":"b","object":"batch","status":"completed","items_count":1,"items":[{` + customID + `"retrieve_id":"r","url":"u"}]}`
	}
	for body, want := range map[string]string{item(`"custom_id":"7",`): "7", item(`"custom_id":"item_4x3shsa3b8",`): "item_4x3shsa3b8"} {
		c, _ := recordingClient(t, body)
		r, err := c.ListBatchItems(context.Background(), "batch_x", BatchItemsParams{})
		if err != nil || r.Data.Items[0].CustomID != want {
			t.Errorf("custom_id %q: %+v (%v)", want, r, err)
		}
	}
	for _, customID := range []string{`"custom_id":7,`, `"custom_id":null,`, ``, `"custom_id":["7"],`} {
		c, _ := recordingClient(t, item(customID))
		var decodeErr *DecodeError
		if _, err := c.ListBatchItems(context.Background(), "batch_x", BatchItemsParams{}); !errors.As(err, &decodeErr) {
			t.Errorf("custom_id %q accepted: %v", customID, err)
		}
	}
}

// TestVisitorSeesThePageBeforeAnUnusableCursor: a page whose continuation
// cursor cannot be sent back is still delivered, and then the walk stops
// without a second request.
func TestVisitorSeesThePageBeforeAnUnusableCursor(t *testing.T) {
	batchItem := `"items":[{"custom_id":"a","retrieve_id":"r","url":"u"}]`
	crawlItem := `"pages":[{"id":"p","retrieve_id":"r","url":"u"}]`
	walks := map[string]func(*Client, func() error) error{
		"crawl cursor 2.5": func(c *Client, seen func() error) error {
			return c.ForEachCrawlPage(context.Background(), "crawl_x", CrawlPagesParams{}, PaginationOptions{},
				func(page *APIResponse[CrawlPagesPage]) error {
					if len(page.Data.Pages) != 1 {
						t.Errorf("pages: %+v", page.Data.Pages)
					}
					return seen()
				})
		},
		"batch cursor out of range": func(c *Client, seen func() error) error {
			return c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{}, PaginationOptions{},
				func(page *APIResponse[BatchItemsPage]) error {
					if len(page.Data.Items) != 1 {
						t.Errorf("items: %+v", page.Data.Items)
					}
					return seen()
				})
		},
	}
	bodies := map[string]string{
		"crawl cursor 2.5":          `{"object":"crawl","status":"completed","pages_count":1,` + crawlItem + `,"cursor":2.5}`,
		"batch cursor out of range": `{"id":"b","object":"batch","status":"completed","items_count":1,` + batchItem + `,"cursor":9007199254740992}`,
	}
	for name, walk := range walks {
		c, rec := recordingClient(t, bodies[name])
		visits := 0
		err := walk(c, func() error { visits++; return nil })
		var stop *PaginationError
		if !errors.As(err, &stop) || stop.Reason != PaginationInvalidCursor {
			t.Errorf("%s: %v", name, err)
		}
		if visits != 1 || rec.count() != 1 {
			t.Errorf("%s: %d visits, %d requests", name, visits, rec.count())
		}
	}
}

// TestEmptyBatchPageEndsTheWalk: a status filter with no match returns
// items [] and cursor 0. The walk delivers that page once and ends
// successfully, without a second request. Cursor 0 on a page with items,
// and another cursor on an empty page, continue the walk.
func TestEmptyBatchPageEndsTheWalk(t *testing.T) {
	empty := func(cursor string) string {
		return `{"id":"batch_x","object":"batch","status":"in_progress","items":[],"items_count":0` + cursor + `}`
	}
	walk := func(c *Client, status string) (int, error) {
		visits := 0
		err := c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{Status: status}, PaginationOptions{MaxPages: 5},
			func(*APIResponse[BatchItemsPage]) error { visits++; return nil })
		return visits, err
	}
	c, rec := recordingClient(t, empty(`,"cursor":0`))
	visits, err := walk(c, BatchItemFailed)
	if err != nil || visits != 1 || rec.count() != 1 {
		t.Fatalf("empty filtered page: %v, %d visits, %d requests", err, visits, rec.count())
	}
	expectEqual(t, "status filter", rec.query("status")[0], BatchItemFailed)
	c, rec = recordingClient(t, batchPage(`"cursor":0`), empty(`,"cursor":0`))
	if _, err := walk(c, ""); err != nil || !reflect.DeepEqual(rec.query("cursor"), []string{"", "0"}) {
		t.Fatalf("cursor 0 on a page with items must continue: %v %v", rec.query("cursor"), err)
	}
	c, rec = recordingClient(t, empty(`,"cursor":7`), empty(""))
	if visits, err := walk(c, ""); err != nil || visits != 2 || !reflect.DeepEqual(rec.query("cursor"), []string{"", "7"}) {
		t.Fatalf("an empty page with cursor 7 must continue: %v %v", rec.query("cursor"), err)
	}
	c, _ = recordingClient(t, empty(`,"cursor":7`))
	_, err = walk(c, "")
	var stop *PaginationError
	if !errors.As(err, &stop) || stop.Reason != PaginationRepeatedCursor {
		t.Fatalf("the repeated-cursor guard must still apply: %v", err)
	}
	c, _ = recordingClient(t, empty(`,"cursor":7`), empty(`,"cursor":8`), empty(`,"cursor":9`), empty(`,"cursor":10`), empty(`,"cursor":11`), empty(`,"cursor":12`))
	_, err = walk(c, "")
	if !errors.As(err, &stop) || stop.Reason != PaginationBudgetExhausted {
		t.Fatalf("the page budget must still apply: %v", err)
	}
}

func TestStartCursorIsChecked(t *testing.T) {
	c := refusingClient(t)
	start := Ptr(int64(maxSafeInteger + 1))
	err := c.ForEachBatchPage(context.Background(), "batch_x", BatchItemsParams{Cursor: start}, PaginationOptions{}, visitAll[BatchItemsPage])
	expectValidation(t, "batch start cursor", err)
	err = c.ForEachCrawlPage(context.Background(), "crawl_x", CrawlPagesParams{Cursor: start}, PaginationOptions{}, visitAll[CrawlPagesPage])
	expectValidation(t, "crawl start cursor", err)
}
