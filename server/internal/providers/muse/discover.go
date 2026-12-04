package muse

import (
	"context"
	"net/http"
	"regexp"
)

const (
	maxPageBytes      = 4 << 20
	maxChunkBytes     = 4 << 20
	maxDiscoveryBytes = 24 << 20
	maxPageChunks     = 128
	maxSettingsChunks = 32
)

var (
	chunkPathPattern      = regexp.MustCompile(`static/(?:immutable/)?chunks/[\w~.-]+\.js`)
	settingsModulePattern = regexp.MustCompile(`\.A\((\d+)\)\.then\(\(\{[^}]*Settings`)
	// fetchSubscriptionAction only: its sibling fetchSubscriptionPlansAction
	// cannot match because the name must follow the closing quote directly.
	actionIDPattern = regexp.MustCompile(`"([0-9a-f]{40,})",[^"]{0,200}"fetchSubscriptionAction"`)
)

// loaderPattern finds the row that loads a module's chunks.
func loaderPattern(moduleID string) *regexp.Regexp {
	return regexp.MustCompile(`[,{\[]` + regexp.QuoteMeta(moduleID) + `,\w+=>\{\w+\.v\(\w+=>Promise\.all\(\[([^\]]*)`)
}

// discovery finds the usage action ID: the signed-in page lists its script
// chunks, one of them names the settings module, a loader row lists that
// module's chunks, and one of those holds the ID. Only the page request
// carries the cookie.
type discovery struct {
	session   *session
	remaining int64
}

func (s *session) discover(ctx context.Context, value string) (string, error) {
	d := &discovery{session: s, remaining: maxDiscoveryBytes}
	page, err := d.page(ctx, value)
	if err != nil {
		return "", err
	}
	settings, err := d.settingsChunks(ctx, chunkPaths(page, maxPageChunks))
	if err != nil {
		return "", err
	}
	for _, path := range settings {
		body, err := d.chunk(ctx, path)
		if err != nil {
			return "", err
		}
		if match := actionIDPattern.FindSubmatch(body); match != nil {
			return string(match[1]), nil
		}
	}
	return "", changedFailure(http.StatusOK)
}

func (d *discovery) page(ctx context.Context, value string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, d.session.provider.baseURL+"/", nil)
	if err != nil {
		return nil, transportFailure(err)
	}
	request.Header.Set("Cookie", cookieName+"="+value)
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", userAgent)
	return d.read(request, maxPageBytes, func(response *http.Response) error {
		switch {
		case refusesCookie(response):
			return &signedOutError{status: response.StatusCode}
		case response.StatusCode != http.StatusOK:
			return d.session.httpFailure(response)
		case response.Header.Get("X-Matched-Path") == "/oidc/logged-out":
			return &signedOutError{status: response.StatusCode}
		}
		return nil
	})
}

// settingsChunks fetches page chunks in order until it has seen both the
// settings module ID and that module's loader row, which may come first.
func (d *discovery) settingsChunks(ctx context.Context, paths []string) ([]string, error) {
	var bodies [][]byte
	var loader *regexp.Regexp
	searched := 0
	for _, path := range paths {
		body, err := d.chunk(ctx, path)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, body)
		if loader == nil {
			if match := settingsModulePattern.FindSubmatch(body); match != nil {
				loader = loaderPattern(string(match[1]))
			}
		}
		for ; loader != nil && searched < len(bodies); searched++ {
			if match := loader.FindSubmatch(bodies[searched]); match != nil {
				if settings := chunkPaths(match[1], maxSettingsChunks); len(settings) > 0 {
					return settings, nil
				}
			}
		}
	}
	return nil, changedFailure(http.StatusOK)
}

func (d *discovery) chunk(ctx context.Context, path string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, d.session.provider.baseURL+"/_next/"+path, nil)
	if err != nil {
		return nil, transportFailure(err)
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", userAgent)
	return d.read(request, maxChunkBytes, func(response *http.Response) error {
		switch {
		case response.StatusCode == http.StatusOK:
			return nil
		case response.StatusCode == http.StatusTooManyRequests, response.StatusCode == http.StatusRequestTimeout, response.StatusCode >= http.StatusInternalServerError:
			return d.session.httpFailure(response)
		default:
			return changedFailure(response.StatusCode)
		}
	})
}

// read charges every body attempt, including a partial read, against the budget.
func (d *discovery) read(request *http.Request, limit int64, check func(*http.Response) error) ([]byte, error) {
	return d.session.do(request, check, func(response *http.Response) ([]byte, error) {
		body, err := readBody(response, min(limit, d.remaining))
		d.remaining = max(0, d.remaining-int64(len(body)))
		return body, err
	})
}

// chunkPaths lists distinct chunk paths in page order, at most limit.
func chunkPaths(text []byte, limit int) []string {
	seen := map[string]bool{}
	var paths []string
	for _, match := range chunkPathPattern.FindAll(text, -1) {
		path := string(match)
		if seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
		if len(paths) == limit {
			break
		}
	}
	return paths
}
