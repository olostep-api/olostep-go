package olostep

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
)

// Every error type of the SDK has a Format method. Each fmt verb prints the
// error message, %q quotes it, and %#v prints the type and selected fields.
// fmt output never contains response bodies, response headers,
// server-supplied text, or the underlying error. Use the fields,
// RawBody, and errors.As or errors.Unwrap to read those on purpose.

// errorDetails holds the private data of an error: the response body and
// the underlying error. Errors keep it behind a pointer, because fmt skips
// Format when it reports a misused verb, such as %w in Printf, and then
// prints a nested pointer as an address only.
type errorDetails struct {
	body  json.RawMessage
	cause error
}

func (d *errorDetails) rawBody() []byte {
	if d == nil {
		return nil
	}
	return bytes.Clone(d.body)
}

func (d *errorDetails) unwrap() error {
	if d == nil {
		return nil
	}
	return d.cause
}

// formatError writes message for every verb: %q quotes it, and %#v writes goSyntax.
func formatError(f fmt.State, verb rune, message, goSyntax string) {
	switch {
	case verb == 'v' && f.Flag('#'):
		_, _ = io.WriteString(f, goSyntax)
	case verb == 'q':
		_, _ = fmt.Fprintf(f, "%q", message)
	default:
		_, _ = io.WriteString(f, message)
	}
}

// ValidationError reports a configuration or a request that the client
// refuses before any network I/O.
type ValidationError struct {
	// Reason says which value is wrong. It never contains the API key or
	// the value itself.
	Reason  string
	details *errorDetails
}

func invalid(reason string) *ValidationError { return &ValidationError{Reason: reason} }

// Error returns the reason with an "olostep:" prefix.
func (e *ValidationError) Error() string {
	return "olostep: invalid configuration or request: " + e.Reason
}

// Unwrap returns the underlying error, such as a JSON encoding error, when there is one.
func (e *ValidationError) Unwrap() error { return e.details.unwrap() }

// GoString returns the type and the reason, without the underlying error.
func (e ValidationError) GoString() string {
	return fmt.Sprintf("&olostep.ValidationError{Reason:%q}", e.Reason)
}

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e ValidationError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e ValidationError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// TransportError reports a failed HTTP exchange. Its message omits the
// request URL and the underlying error text. errors.Is still recognizes
// context cancellation and deadline errors through Unwrap. A POST, PATCH,
// PUT, or DELETE request that ends with this error can still have reached
// the API.
type TransportError struct{ details *errorDetails }

func transportError(cause error) *TransportError {
	return &TransportError{&errorDetails{cause: safeTransportCause(cause)}}
}

// safeTransportCause keeps only safe facts of a transport failure:
// cancellation and deadlines as the context errors, the refused second
// attempt of a mutation, and otherwise the kind of failure and whether it
// was a timeout. It never returns the original error. That error, or an
// error inside it, can quote the request URL or text from the server or
// from a custom transport, such as a malformed Location header.
func safeTransportCause(cause error) error {
	switch {
	case cause == nil:
		return nil
	case errors.Is(cause, context.Canceled):
		return context.Canceled
	case errors.Is(cause, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(cause, errSecondAttempt):
		return errSecondAttempt
	}
	return withheldError{kind: failureKind(cause), timeout: anyTimeout(cause)}
}

// failureKind names the kind of a transport failure without its text.
func failureKind(err error) string {
	var dnsError *net.DNSError
	var certError *tls.CertificateVerificationError
	var opError *net.OpError
	switch {
	case errors.As(err, &dnsError):
		return "DNS lookup failed"
	case errors.As(err, &certError):
		return "TLS certificate check failed"
	case errors.As(err, &opError) && opError.Op == "proxyconnect":
		return "proxy connection failed"
	case errors.As(err, &opError) && opError.Op == "dial":
		return "connection failed"
	case errors.As(err, &opError):
		return "network error"
	}
	return "transport error"
}

// anyTimeout reports whether any error in the chain says that it timed out.
// It looks past wrappers that report false, such as the *url.Error that
// net/http puts around the error of a transport.
func anyTimeout(err error) bool {
	for err != nil {
		if t, ok := err.(interface{ Timeout() bool }); ok && t.Timeout() {
			return true
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, inner := range joined.Unwrap() {
				if anyTimeout(inner) {
					return true
				}
			}
			return false
		}
		err = errors.Unwrap(err)
	}
	return false
}

// withheldError replaces the cause of a transport failure. It names only
// the kind of failure, and it reports a timeout through net.Error.
type withheldError struct {
	kind    string
	timeout bool
}

func (e withheldError) Error() string {
	if e.timeout {
		return "olostep: " + e.kind + " (timeout)"
	}
	return "olostep: " + e.kind
}
func (e withheldError) Timeout() bool   { return e.timeout }
func (e withheldError) Temporary() bool { return false }

// Error returns a fixed message without the request URL.
func (e *TransportError) Error() string { return "olostep: HTTP transport failed" }

// Unwrap returns the cause: context.Canceled, context.DeadlineExceeded, or
// an error that names only the kind of failure, such as a failed DNS lookup
// or connection, and reports a timeout through net.Error. It never holds the
// request URL or text from the server or from a custom transport.
func (e *TransportError) Unwrap() error { return e.details.unwrap() }

// GoString returns the type only, without the underlying error.
func (e TransportError) GoString() string { return "&olostep.TransportError{}" }

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e TransportError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e TransportError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// APIError reports a response with a status outside 200 to 299. Its
// message and its fmt output never contain the response body or headers.
type APIError struct {
	// StatusCode is the HTTP status code of the response.
	StatusCode int
	// Headers are the HTTP headers of the response, such as Retry-After.
	Headers http.Header
	details *errorDetails
}

// Error returns a message with the status code only.
func (e *APIError) Error() string { return fmt.Sprintf("olostep: API returned HTTP %d", e.StatusCode) }

// RawBody returns the response body. It can contain sensitive server content,
// so the error message never includes it.
func (e *APIError) RawBody() []byte { return e.details.rawBody() }

// GoString returns the type and the status code, without the body or headers.
func (e APIError) GoString() string {
	return fmt.Sprintf("&olostep.APIError{StatusCode:%d}", e.StatusCode)
}

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e APIError) Format(f fmt.State, verb rune) { formatError(f, verb, e.Error(), e.GoString()) }

// DecodeError reports a successful response whose body does not match the
// expected JSON shape, such as a missing required field or a field of the
// wrong JSON type. The client received a 2xx status, but a gateway can
// also send one without forwarding the request, so a POST, PATCH, PUT, or
// DELETE request that ends with this error may have run on the server.
// Resource.ScrapeResult also returns it, with StatusCode 0, when the result
// does not match. That call sends no request. The message and the fmt
// output never contain the response body or headers.
type DecodeError struct {
	// StatusCode is the HTTP status code of the response.
	StatusCode int
	// Headers are the HTTP headers of the response.
	Headers http.Header
	// Field is the JSON name of the response field that does not match the
	// API contract, such as "total_urls". It is empty when the problem is
	// not one field, for example when the body is not a JSON object.
	Field   string
	details *errorDetails
}

// LogValue gives log/slog the error message only, as Error does.
func (e APIError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Error returns the message with the field name when known.
func (e *DecodeError) Error() string {
	const message = "olostep: response could not be decoded"
	if e.Field == "" {
		return message
	}
	return fmt.Sprintf("%s: field %q", message, e.Field)
}

// Unwrap returns the JSON decoding error or the shape error.
func (e *DecodeError) Unwrap() error { return e.details.unwrap() }

// RawBody returns the response body, or the result object for an error from
// Resource.ScrapeResult. It can contain sensitive server content, so the
// error message never includes it.
func (e *DecodeError) RawBody() []byte { return e.details.rawBody() }

// GoString returns the type, status code, and field name.
func (e DecodeError) GoString() string {
	return fmt.Sprintf("&olostep.DecodeError{StatusCode:%d, Field:%q}", e.StatusCode, e.Field)
}

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e DecodeError) Format(f fmt.State, verb rune) { formatError(f, verb, e.Error(), e.GoString()) }

// ResponseLimitError reports a response body larger than the configured
// limit. The client checks the size before it looks at the status, so the
// response can be a success or an error, such as a 413 from a gateway. A
// POST, PATCH, PUT, or DELETE request that ends with this error may have
// run on the server.
type ResponseLimitError struct {
	// StatusCode is the HTTP status code that the client received. It can be
	// outside 200 to 299.
	StatusCode int
	// Limit is the configured limit in bytes.
	Limit int64
}

// LogValue gives log/slog the error message only, as Error does.
func (e DecodeError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Error returns a fixed message.
func (e *ResponseLimitError) Error() string {
	return "olostep: response exceeds the configured byte limit"
}

// GoString returns the type, the status code, and the limit.
func (e ResponseLimitError) GoString() string {
	return fmt.Sprintf("&olostep.ResponseLimitError{StatusCode:%d, Limit:%d}", e.StatusCode, e.Limit)
}

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e ResponseLimitError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e ResponseLimitError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// WaitTimeoutError reports that MaxWait ran out. The job can still be running.
type WaitTimeoutError struct {
	// JobID is the ID of the batch or crawl.
	JobID string
}

// Error returns a fixed message.
func (e *WaitTimeoutError) Error() string {
	return "olostep: local wait budget exhausted; remote job may still run"
}

// Unwrap returns context.DeadlineExceeded, so that errors.Is and IsTimeout recognize it.
func (e *WaitTimeoutError) Unwrap() error { return context.DeadlineExceeded }

// GoString returns the type only.
func (e WaitTimeoutError) GoString() string { return "&olostep.WaitTimeoutError{}" }

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e WaitTimeoutError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e WaitTimeoutError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// UnexpectedJobStateError reports a job status other than completed or in_progress.
type UnexpectedJobStateError struct {
	// JobID is the ID of the batch or crawl.
	JobID string
	// Status is the status that the API returned. fmt output never shows it.
	Status string
	// response is the status response that stopped the wait.
	response *APIResponse[Resource]
}

// LastResponse returns the status response that stopped the wait, so that
// you can read the job without another request, for example Data.Error of a
// batch. It is nil when the wait did not create the error. It can hold
// sensitive server content, so fmt and log/slog output never show it.
func (e *UnexpectedJobStateError) LastResponse() *APIResponse[Resource] { return e.response }

// Error returns a fixed message.
func (e *UnexpectedJobStateError) Error() string {
	return "olostep: unexpected job state; stopped waiting"
}

// GoString returns the type only, without the status that the server sent.
func (e UnexpectedJobStateError) GoString() string { return "&olostep.UnexpectedJobStateError{}" }

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e UnexpectedJobStateError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e UnexpectedJobStateError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// PaginationStopReason says why a page walk stopped early.
type PaginationStopReason string

// Reasons for a PaginationError.
const (
	PaginationRepeatedCursor  PaginationStopReason = "repeated cursor"
	PaginationBudgetExhausted PaginationStopReason = "page budget exhausted"
	PaginationInvalidCursor   PaginationStopReason = "invalid cursor"
)

// PaginationError reports a page walk that stopped before the last page.
type PaginationError struct {
	// Reason says why the walk stopped.
	Reason PaginationStopReason
	// NextCursor is the cursor to resume from, when there is one.
	NextCursor *int64
}

// Error returns the reason with an "olostep:" prefix.
func (e *PaginationError) Error() string { return "olostep: pagination stopped: " + string(e.Reason) }

// GoString returns the type and the reason.
func (e PaginationError) GoString() string {
	return fmt.Sprintf("&olostep.PaginationError{Reason:%q}", e.Reason)
}

// Format prints the error message for every fmt verb, and GoString for %#v.
func (e PaginationError) Format(f fmt.State, verb rune) {
	formatError(f, verb, e.Error(), e.GoString())
}

// LogValue gives log/slog the error message only, as Error does.
func (e PaginationError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

var (
	errNotJSONObject  = errors.New("response body is not a JSON object")
	errMissingField   = errors.New("response body misses a required field")
	errWrongFieldType = errors.New("a required response field has the wrong JSON type")
	errAmbiguousField = errors.New("a response field name differs only in letter case from a modeled field")
	errNotSuccessful  = errors.New("the response has success other than true")
	errSecondAttempt  = errors.New("olostep: a POST, PATCH, PUT, or DELETE request is never sent twice")
)

// IsTimeout reports whether err comes from a client request timeout or a
// context deadline.
func IsTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}
