package providertool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const (
	manifestTimeout  = 10 * time.Second
	maxManifestBytes = 16 << 10
)

// release is a validated manifest: a plain version, the exact release URL for
// this platform, and a lowercase sha512.
type release struct {
	version, url, sha512 string
}

func (r release) id() string { return r.sha512[:32] }

// fetchManifest reads Google's manifest for key and validates it against a.
func fetchManifest(ctx context.Context, transport http.RoundTripper, key string, a artifact) (release, error) {
	requestContext, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	response, err := get(requestContext, transport, manifestURL(key), manifestTimeout)
	if err != nil {
		return release{}, ErrManifestUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("%w: HTTP %d", ErrManifestUnavailable, response.StatusCode)
	}
	if response.ContentLength > maxManifestBytes {
		return release{}, ErrManifestInvalid
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxManifestBytes+1))
	if err != nil {
		return release{}, ErrManifestUnavailable
	}
	if len(body) > maxManifestBytes {
		return release{}, ErrManifestInvalid
	}
	return parseManifest(body, a)
}

func parseManifest(body []byte, a artifact) (release, error) {
	var manifest struct {
		Version string `json:"version"`
		URL     string `json:"url"`
		SHA512  string `json:"sha512"`
	}
	if json.Unmarshal(body, &manifest) != nil {
		return release{}, ErrManifestInvalid
	}
	digest := strings.ToLower(manifest.SHA512)
	if !providercli.ValidVersion(manifest.Version) || !validSHA512(digest) ||
		!a.releaseURLPattern(manifest.Version).MatchString(manifest.URL) {
		return release{}, ErrManifestInvalid
	}
	return release{version: manifest.Version, url: manifest.URL, sha512: digest}, nil
}
