package providertool

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

const (
	downloadTimeout  = 45 * time.Minute
	progressInterval = 250 * time.Millisecond
)

// boundedTransport mirrors the manager's release transport: environment
// proxies and 10 s connect, 10 s TLS, and 20 s header limits.
func boundedTransport() http.RoundTripper {
	return &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second}
}

// get sends one GET with no cookie jar, no credentials, and no redirects: a
// redirect is returned as the response and refused by the caller's status
// check.
func get(ctx context.Context, transport http.RoundTripper, url string, timeout time.Duration) (*http.Response, error) {
	if transport == nil {
		transport = boundedTransport()
	}
	client := &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Headroom")
	return client.Do(request)
}

// download streams the release to destination, which must not exist, hashing
// it as it goes. It returns ErrDownload for any network or size failure,
// ErrChecksum for a digest mismatch, and ErrWrite for a local failure.
func (i Installer) download(ctx context.Context, r release, destination string) error {
	requestContext, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	response, err := get(requestContext, i.Transport, r.url, downloadTimeout)
	if err != nil {
		return ErrDownload
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP %d", ErrDownload, response.StatusCode)
	}
	limit := i.byteCap()
	if response.ContentLength > limit {
		return fmt.Errorf("%w: the release is larger than %d bytes", ErrDownload, limit)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return writeFailed(err)
	}
	defer file.Close()
	if err = securePrivateFile(destination); err != nil {
		return err
	}
	hash := sha512.New()
	progress := &progressWriter{report: i.report, version: r.version, total: response.ContentLength}
	written, err := copyBody(io.MultiWriter(file, hash, progress), response.Body, limit)
	if err != nil {
		return err
	}
	if response.ContentLength >= 0 && written != response.ContentLength {
		return fmt.Errorf("%w: the download ended early", ErrDownload)
	}
	if err = file.Close(); err != nil {
		return writeFailed(err)
	}
	if hex.EncodeToString(hash.Sum(nil)) != r.sha512 {
		return ErrChecksum
	}
	return nil
}

// copyBody copies at most limit bytes and tells a read failure (ErrDownload)
// from a write failure (ErrWrite).
func copyBody(destination io.Writer, body io.Reader, limit int64) (int64, error) {
	buffer := make([]byte, 256<<10)
	var written int64
	for {
		n, readErr := body.Read(buffer)
		if n > 0 {
			if written+int64(n) > limit {
				return written, fmt.Errorf("%w: the release is larger than %d bytes", ErrDownload, limit)
			}
			if _, err := destination.Write(buffer[:n]); err != nil {
				return written, writeFailed(err)
			}
			written += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			return written, nil
		}
		if readErr != nil {
			return written, ErrDownload
		}
	}
}

// progressWriter reports downloaded bytes at most once per progressInterval.
type progressWriter struct {
	report  func(Event)
	version string
	total   int64
	done    int64
	last    time.Time
}

func (p *progressWriter) Write(data []byte) (int, error) {
	p.done += int64(len(data))
	if now := time.Now(); p.last.IsZero() || now.Sub(p.last) >= progressInterval {
		p.last = now
		total := p.total
		if total < 0 {
			total = -1
		}
		p.report(Event{Phase: PhaseDownloading, Version: p.version, Done: p.done, Total: total})
	}
	return len(data), nil
}
