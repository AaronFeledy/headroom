package muse

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type retryState uint8

const (
	retryOff retryState = iota
	retryReady
	retrySpent
)

const (
	userAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
	signInOrigin   = "https://auth.muse.ai/"
	actionBody     = `[{"includeAgreement":false}]`
	maxActionBytes = 1 << 20
)

// session is one Fetch. discovered holds an action ID found during it that
// has not yet returned usage, so later candidates reuse it.
type session struct {
	provider   *Provider
	discovered string
	retry      retryState
	contacted  atomic.Bool
}

// readUsage returns *signedOutError when muse.ai refuses the cookie and
// *failureError for any other failure. A remembered action ID that muse.ai no
// longer knows is rediscovered and retried once.
func (s *session) readUsage(ctx context.Context, value string) (report, error) {
	id, fresh := s.provider.actionID, false
	if id == "" {
		if s.discovered == "" {
			discovered, err := s.discover(ctx, value)
			if err != nil {
				return report{}, err
			}
			s.discovered = discovered
		}
		id, fresh = s.discovered, true
	}
	decoded, err := s.post(ctx, id, value)
	var stale *staleActionError
	if errors.As(err, &stale) && !fresh && s.retry != retrySpent {
		s.retry = retryOff
		s.provider.actionID = ""
		if s.discovered, err = s.discover(ctx, value); err != nil {
			return report{}, err
		}
		id = s.discovered
		decoded, err = s.post(ctx, id, value)
	}
	if errors.As(err, &stale) {
		s.provider.actionID = ""
		return report{}, changedFailure(stale.status)
	}
	if err != nil {
		return report{}, err
	}
	s.provider.actionID = id
	return decoded, nil
}

func (s *session) post(ctx context.Context, id, value string) (report, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.provider.baseURL+"/", strings.NewReader(actionBody))
	if err != nil {
		return report{}, transportFailure(err)
	}
	request.Header.Set("Cookie", cookieName+"="+value)
	request.Header.Set("Accept", "text/x-component")
	request.Header.Set("Next-Action", id)
	request.Header.Set("Origin", s.provider.baseURL)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Sec-Fetch-Mode", "cors")
	request.Header.Set("Sec-Fetch-Dest", "empty")
	request.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	request.Header.Set("User-Agent", userAgent)
	body, err := s.do(request, func(response *http.Response) error {
		switch {
		case refusesCookie(response):
			return &signedOutError{status: response.StatusCode}
		case response.StatusCode == http.StatusBadRequest, response.StatusCode == http.StatusNotFound, response.StatusCode == http.StatusConflict:
			return &staleActionError{status: response.StatusCode}
		case response.StatusCode != http.StatusOK:
			return s.httpFailure(response)
		}
		return nil
	}, func(response *http.Response) ([]byte, error) {
		return readBody(response, maxActionBytes)
	})
	if err != nil {
		return report{}, err
	}
	decoded, err := decodeReport(body)
	if err != nil {
		return report{}, changedFailure(http.StatusOK)
	}
	return decoded, nil
}

func (s *session) do(request *http.Request, check func(*http.Response) error, read func(*http.Response) ([]byte, error)) ([]byte, error) {
	host, port := request.URL.Hostname(), request.URL.Port()
	if port == "" {
		port = "443"
		if request.URL.Scheme == "http" {
			port = "80"
		}
	}
	origin := net.JoinHostPort(host, port)
	originIP := net.ParseIP(host)
	var direct atomic.Bool
	trace := &httptrace.ClientTrace{
		// GetConn names the selected target (the proxy when used); ConnectDone
		// names the resolved address, and can fire even if TLS never completes.
		GetConn: func(address string) { direct.Store(strings.EqualFold(address, origin)) },
		ConnectDone: func(_, address string, err error) {
			dialHost, dialPort, splitErr := net.SplitHostPort(address)
			if err == nil && direct.Load() && splitErr == nil && dialPort == port &&
				(originIP == nil || originIP.Equal(net.ParseIP(dialHost))) {
				s.contacted.Store(true)
			}
		},
		GotConn: func(httptrace.GotConnInfo) { s.contacted.Store(true) },
		// With a plaintext HTTP proxy, the handshake starts only after CONNECT succeeds.
		TLSHandshakeStart: func() { s.contacted.Store(true) },
	}
	ctx := httptrace.WithClientTrace(request.Context(), trace)
	first := request.WithContext(ctx)
	body, err := s.send(first, check, read)
	var failure *failureError
	if s.retry != retryReady || ctx.Err() != nil || !errors.As(err, &failure) ||
		failure.failure.Kind != usage.FailureTransient || !failure.failure.RetryAfter.IsZero() {
		return body, err
	}
	s.retry = retrySpent
	delay := s.provider.drawRetryDelay(minRetryWait, maxRetryWait)
	if err := s.provider.waitRetry(ctx, delay); err != nil {
		return nil, transportFailure(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, transportFailure(err)
	}
	repeat := request.Clone(ctx)
	if request.GetBody != nil {
		repeatBody, err := request.GetBody()
		if err != nil {
			return nil, transportFailure(err)
		}
		repeat.Body = repeatBody
	}
	return s.send(repeat, check, read)
}

func (s *session) send(request *http.Request, check func(*http.Response) error, read func(*http.Response) ([]byte, error)) ([]byte, error) {
	response, err := s.provider.httpClient.Do(request)
	if err != nil {
		return nil, transportFailure(err)
	}
	s.contacted.Store(true)
	// Closing an error response without draining keeps a slow body out of the retry wait.
	defer response.Body.Close()
	if err := check(response); err != nil {
		return nil, err
	}
	return read(response)
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// failed reports a reading that failed without refusing the cookie.
func (s *session) failed(ctx context.Context, data usage.UsageData, err error) (usage.UsageData, error) {
	var failure *failureError
	if !errors.As(err, &failure) {
		failure = &failureError{failure: &usage.FetchFailure{Kind: usage.FailureOther}, message: failedMessage}
	}
	data.FetchFailure = failure.failure
	data.Error = &failure.message
	return data, ctx.Err()
}

// refusesCookie is a reply that rejects the session cookie.
func refusesCookie(response *http.Response) bool {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	}
	redirect := response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest
	return redirect && strings.HasPrefix(response.Header.Get("Location"), signInOrigin)
}

// readBody returns bytes already consumed even on failure so callers can charge their budget.
func readBody(response *http.Response, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return body, transportFailure(err)
	}
	if int64(len(body)) > limit {
		return body, changedFailure(response.StatusCode)
	}
	return body, nil
}
