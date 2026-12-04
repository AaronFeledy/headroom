package muse

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	changedMessage     = "muse.ai changed; Headroom could not find its usage request."
	rateLimitedMessage = "muse.ai is limiting usage requests. Will retry."
	failedMessage      = "muse.ai usage request failed. Will retry."
	timedOutMessage    = "muse.ai usage request timed out. Will retry."
	statusFormat       = "muse.ai usage request failed with HTTP %d."
)

var errUsageResponse = errors.New("muse: usage response changed")

// signedOutError is muse.ai refusing a cookie: 401, 403, or a redirect to its
// sign-in host.
type signedOutError struct{ status int }

func (e *signedOutError) Error() string { return "muse: signed out" }

// staleActionError is a usage request whose action ID muse.ai no longer knows.
type staleActionError struct{ status int }

func (e *staleActionError) Error() string { return "muse: usage action unavailable" }

// failureError is a reading that failed with the cookie still signed in.
type failureError struct {
	failure *usage.FetchFailure
	message string
}

func (e *failureError) Error() string { return e.message }

func changedFailure(status int) *failureError {
	return &failureError{failure: &usage.FetchFailure{Kind: usage.FailureOther, Operation: usage.OperationUsage, HTTPStatus: status}, message: changedMessage}
}

func transportFailure(err error) *failureError {
	// net/http wraps a connection closed before the initial reply in url.Error.
	// Don't search through unrelated errors, such as TLS verification failures.
	var requestError *url.Error
	if err == io.EOF || (errors.As(err, &requestError) && requestError.Err == io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	message := failedMessage
	if usage.IsTimeout(err) {
		message = timedOutMessage
	}
	return &failureError{failure: usage.TransportFailure(err), message: message}
}

// httpFailure reports a reply that says nothing about the cookie or the
// action ID: 429 is rate limited and 408 or 5xx transient.
func (s *session) httpFailure(response *http.Response) *failureError {
	failure := usage.HTTPFailure(response)
	switch failure.Kind {
	case usage.FailureRateLimited:
		return &failureError{failure: failure, message: rateLimitedMessage}
	case usage.FailureTransient:
		failure.RetryAfter = usage.ParseRetryAfter(response.Header.Get("Retry-After"), s.provider.now())
		return &failureError{failure: failure, message: failedMessage}
	case usage.FailureAuth, usage.FailureOther:
	}
	failure.Kind = usage.FailureOther
	return &failureError{failure: failure, message: fmt.Sprintf(statusFormat, response.StatusCode)}
}
