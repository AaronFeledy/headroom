package muse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	userAgent       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
	signInOrigin    = "https://auth.muse.ai/"
	actionBody      = `[{"includeAgreement":false}]`
	maxActionBytes  = 1 << 20
	maxDrainedBytes = 64 << 10
)

// session is one Fetch. discovered holds an action ID found during it that
// has not yet returned usage, so later candidates reuse it.
type session struct {
	provider   *Provider
	discovered string
	responded  bool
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
	if errors.As(err, &stale) && !fresh {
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
	response, err := s.do(request)
	if err != nil {
		return report{}, err
	}
	defer drain(response)
	switch {
	case refusesCookie(response):
		return report{}, &signedOutError{status: response.StatusCode}
	case response.StatusCode == http.StatusBadRequest, response.StatusCode == http.StatusNotFound, response.StatusCode == http.StatusConflict:
		return report{}, &staleActionError{status: response.StatusCode}
	case response.StatusCode != http.StatusOK:
		return report{}, httpFailure(response)
	}
	body, err := readBody(response, maxActionBytes)
	if err != nil {
		return report{}, err
	}
	decoded, err := decodeReport(body)
	if err != nil {
		return report{}, changedFailure(response.StatusCode)
	}
	return decoded, nil
}

func (s *session) do(request *http.Request) (*http.Response, error) {
	response, err := s.provider.httpClient.Do(request)
	if err != nil {
		return nil, transportFailure(err)
	}
	s.responded = true
	return response, nil
}

// failed reports a reading that failed while the cookie was accepted. Any
// reply from muse.ai this Fetch holds the poll spacing, so a failure
// partway through discovery never starts a quick retry.
func (s *session) failed(ctx context.Context, data usage.UsageData, err error) (usage.UsageData, error) {
	var failure *failureError
	if !errors.As(err, &failure) {
		failure = &failureError{failure: &usage.FetchFailure{Kind: usage.FailureOther}, message: failedMessage}
	}
	failure.failure.Responded = failure.failure.Responded || s.responded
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

// readBody reads at most limit bytes; a longer body means the site changed.
func readBody(response *http.Response, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, transportFailure(err)
	}
	if int64(len(body)) > limit {
		return nil, changedFailure(response.StatusCode)
	}
	return body, nil
}

// drain is best effort: the reply was already classified or read.
func drain(response *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxDrainedBytes))
	_ = response.Body.Close()
}
