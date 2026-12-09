package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"golang.org/x/term"
)

type desktopLookKey struct{}

// DesktopUsageRequest encodes the snapshot request for the desktop bridge.
func DesktopUsageRequest(ctx context.Context) []byte {
	if ctx.Value(desktopLookKey{}) == true {
		return []byte(`{"schema":1,"product":"Headroom","command":"usage","look":true}`)
	}
	return []byte(`{"schema":1,"product":"Headroom","command":"usage"}`)
}

func (options Options) defaults() Options {
	if options.tlsSession == nil {
		options.tlsSession = &tlsSession{entries: map[string]*tlsEntry{}}
	}
	if options.Env == nil {
		options.Env = os.Environ()
	}
	if options.Stdin == nil {
		options.Stdin = os.Stdin
	}
	if options.Stdout == nil {
		options.Stdout = os.Stdout
	}
	if options.Stderr == nil {
		options.Stderr = os.Stderr
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.HTTPClient == nil {
		options.HTTPClient = &http.Client{Timeout: 12 * time.Second}
	}
	client := *options.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("redirects are disabled") }
	options.HTTPClient = &client
	if options.IsTerminal == nil {
		options.IsTerminal = func(writer io.Writer) bool {
			file, ok := writer.(*os.File)
			if !ok {
				return false
			}
			return term.IsTerminal(int(file.Fd()))
		}
	}
	if options.Version == "" {
		options.Version = "dev"
	}
	if options.WatchInterval <= 0 {
		options.WatchInterval = 30 * time.Second
	}
	return options
}

func terminalWidth(writer io.Writer) int {
	file, ok := writer.(*os.File)
	if !ok {
		return 80
	}
	width, _, err := term.GetSize(int(file.Fd()))
	if err != nil || width <= 0 {
		return 80
	}
	return width
}
