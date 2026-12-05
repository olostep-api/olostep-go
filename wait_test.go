package olostep

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func batchStatus(status string) string {
	return `{"id":"batch_x","object":"batch","status":"` + status + `","created":1,"total_urls":1,"completed_urls":0}`
}

func TestWaitCompletionUnknownStateAndBudget(t *testing.T) {
	t.Run("completion", func(t *testing.T) {
		c, rec := recordingClient(t, batchStatus(StatusInProgress), batchStatus(StatusCompleted))
		r, err := c.WaitForBatch(context.Background(), "batch_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
		if err != nil || r.Data.Status != StatusCompleted || rec.count() != 2 {
			t.Fatalf("wait did not complete: %v", err)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		c, _ := recordingClient(t, `{"id":"crawl_x","object":"crawl","status":"future_state","created":1,"start_url":"https://example.com"}`)
		_, err := c.WaitForCrawl(context.Background(), "crawl_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
		var unknown *UnexpectedJobStateError
		if !errors.As(err, &unknown) || unknown.Status != "future_state" {
			t.Fatalf("unknown state was not stopped: %v", err)
		}
		if last := unknown.LastResponse(); last == nil || last.Data.ID != "crawl_x" || last.StatusCode != http.StatusOK {
			t.Fatalf("the error does not keep the last response: %v", last)
		}
	})
	t.Run("failed batch keeps its error", func(t *testing.T) {
		failed := `{"id":"batch_x","object":"batch","status":"failed","created":1,"total_urls":1,"completed_urls":0,"error":{"type":"storage_write_failed","message":"write failed"}}`
		c, _ := recordingClient(t, failed)
		_, err := c.WaitForBatch(context.Background(), "batch_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
		var unknown *UnexpectedJobStateError
		if !errors.As(err, &unknown) || unknown.Status != "failed" {
			t.Fatalf("failed state was not stopped: %v", err)
		}
		last := unknown.LastResponse()
		if last == nil || last.Data.Error == nil || last.Data.Error.Type != "storage_write_failed" || last.Data.Error.Message != "write failed" {
			t.Fatalf("the last response lost the batch error: %v", last)
		}
	})
	t.Run("budget", func(t *testing.T) {
		c := injectedClient(t, blockingTransport)
		start := time.Now()
		_, err := c.WaitForBatch(context.Background(), "batch_x", WaitOptions{MaxWait: 20 * time.Millisecond, PollInterval: time.Millisecond})
		var expired *WaitTimeoutError
		if !errors.As(err, &expired) || !IsTimeout(err) || time.Since(start) > time.Second {
			t.Fatalf("wait budget not enforced across HTTP call: %v", err)
		}
	})
	t.Run("caller cancellation", func(t *testing.T) {
		c, _ := recordingClient(t, batchStatus(StatusInProgress))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.WaitForBatch(ctx, "batch_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
		var transportErr *TransportError
		if !errors.As(err, &transportErr) || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not reported: %v", err)
		}
	})
	t.Run("invalid options", func(t *testing.T) {
		_, err := refusingClient(t).WaitForBatch(context.Background(), "batch_x", WaitOptions{})
		expectValidation(t, "zero wait options", err)
	})
}

// TestWaitKeepsNonContextErrors: only errors that a context caused become
// WaitTimeoutError or TransportError. An API error that arrives after the
// wait budget ended stays an APIError, and a request that fails validation
// stays a ValidationError, also when the caller's context is canceled.
func TestWaitKeepsNonContextErrors(t *testing.T) {
	c := injectedClient(t, func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return jsonResponse(r, http.StatusServiceUnavailable, `{"detail":"busy"}`), nil
	})
	_, err := c.WaitForBatch(context.Background(), "batch_x", WaitOptions{MaxWait: 20 * time.Millisecond, PollInterval: time.Millisecond})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected the APIError, got %v", err)
	}
	var zero Client
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = zero.WaitForCrawl(ctx, "crawl_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
	expectValidation(t, "uninitialized client with a canceled context", err)
	_, err = injectedClient(t, blockingTransport).WaitForBatch(ctx, "batch_x", WaitOptions{MaxWait: time.Second, PollInterval: time.Millisecond})
	var transportErr *TransportError
	if !errors.As(err, &transportErr) || !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller's cancellation must stay a TransportError: %v", err)
	}
}
