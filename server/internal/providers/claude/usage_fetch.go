package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

// fetchUsage makes at most one parameterized usage request. The same body
// carries the ordinary windows and the cedar_ember reset-status block. Claude
// may reject the parameter outright; that rejection is remembered per access
// token so later polls use the plain URL until the window expires. Once a
// token has already succeeded with the parameter, a later 403 reflects an
// account or permission error rather than parameter rejection.
func (c *Client) fetchUsage(ctx context.Context, creds *credentials) (usage.UsageData, *bankStatus, bool, *statusError, error) {
	endpoint, parameterized := c.usageEndpoint(creds.accessToken)
	data, status, canFetchPrepaid, statusErr, err := c.requestUsage(ctx, endpoint, creds)
	if err == nil && statusErr == nil && parameterized {
		c.rememberParameterAcceptance(creds.accessToken)
	}
	if err != nil || !parameterized || !parameterRejected(statusErr) {
		return data, status, canFetchPrepaid, statusErr, err
	}
	if statusErr.statusCode == http.StatusForbidden && c.parameterAccepted(creds.accessToken) {
		return data, status, canFetchPrepaid, statusErr, err
	}
	plainData, plainStatus, plainCanFetchPrepaid, plainStatusErr, plainErr := c.requestUsage(ctx, c.usageURL, creds)
	// Record parameter rejection only when the plain URL succeeds; if both fail
	// (e.g. a suspended account returning 403), keep the parameter eligible once
	// the account recovers.
	if plainErr == nil && plainStatusErr == nil {
		c.rememberParameterRejection(creds.accessToken)
	}
	return plainData, plainStatus, plainCanFetchPrepaid, plainStatusErr, plainErr
}

func (c *Client) requestUsage(ctx context.Context, endpoint string, creds *credentials) (usage.UsageData, *bankStatus, bool, *statusError, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return usage.UsageData{}, nil, false, nil, fmt.Errorf("build usage request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+creds.accessToken)
	req.Header.Set("anthropic-beta", betaHeader)
	req.Header.Set("User-Agent", c.userAgent())
	resp, err := c.client.Do(req)
	if err != nil {
		return usage.UsageData{}, nil, false, nil, usage.TransportFailure(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		failure := usage.HTTPFailure(resp)
		return usage.UsageData{}, nil, false, &statusError{statusCode: resp.StatusCode, body: string(body), failure: failure}, nil
	}
	if err != nil {
		return usage.UsageData{}, nil, false, nil, usage.TransportFailure(err)
	}
	parsed, err := parseUsageResponse(body, creds.subscriptionType)
	if err != nil {
		return usage.UsageData{}, nil, false, nil, err
	}
	var raw usageResponse
	_ = json.Unmarshal(body, &raw)
	return parsed, parseBankStatus(body), raw.hasSpendPurchaseSignal(), nil, nil
}

func (c *Client) usageEndpoint(token string) (string, bool) {
	c.emberMu.Lock()
	defer c.emberMu.Unlock()
	if c.emberToken == token && time.Now().Before(c.emberUntil) {
		return c.usageURL, false
	}
	return withCedarEmberParam(c.usageURL), true
}

func (c *Client) rememberParameterAcceptance(token string) {
	c.emberMu.Lock()
	defer c.emberMu.Unlock()
	c.emberAcceptedToken = token
}

func (c *Client) parameterAccepted(token string) bool {
	c.emberMu.Lock()
	defer c.emberMu.Unlock()
	return token != "" && c.emberAcceptedToken == token
}

func (c *Client) rememberParameterRejection(token string) {
	c.emberMu.Lock()
	defer c.emberMu.Unlock()
	if c.emberAcceptedToken == token {
		c.emberAcceptedToken = ""
	}
	c.emberToken = token
	c.emberUntil = time.Now().Add(paramRejectionTTL)
}

func withCedarEmberParam(raw string) string {
	if strings.Contains(raw, "?") {
		return raw + "&cedar_ember=1"
	}
	return raw + "?cedar_ember=1"
}

func parameterRejected(statusErr *statusError) bool {
	if statusErr == nil {
		return false
	}
	if statusErr.statusCode == http.StatusBadRequest {
		return true
	}
	return statusErr.statusCode == http.StatusForbidden && !strings.Contains(statusErr.body, "user:profile")
}
