package cli

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const lookPath = usagePath + "/look"

type lookAction func(context.Context) error

func (send lookAction) start(ctx context.Context) func() {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A look is best effort. Never render its response or retry it.
		_ = send(ctx)
	}()
	return func() {
		cancel()
		// An unresponsive transport must not hold the terminal on exit.
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func hasMuse(providers []Provider) bool {
	for _, provider := range providers {
		if provider.Type() == "Muse" {
			return true
		}
	}
	return false
}

func httpLook(options Options, endpoint, token string) lookAction {
	client := options.HTTPClient
	if token != "" {
		entry, ok := options.tlsSession.usageEntry(endpoint, token)
		if !ok {
			return nil
		}
		// The usage read owns the pin and all TLS recovery.
		endpoint, client = entry.endpoint, entry.client
	}
	target, err := url.Parse(endpoint)
	if err != nil || token != "" && target.Scheme != "https" {
		return nil
	}
	target.Path = strings.TrimSuffix(target.Path, usagePath) + lookPath
	agent := "Headroom/" + options.Version
	return func(ctx context.Context) error {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
		if err != nil {
			return err
		}
		request.Header.Set("User-Agent", agent)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		return response.Body.Close()
	}
}

func sshLook(runner SSHFunc, destination string) lookAction {
	return func(ctx context.Context) error {
		_, err := requestSSH(ctx, runner, sshCall{destination, http.MethodPost, lookPath})
		return err
	}
}
