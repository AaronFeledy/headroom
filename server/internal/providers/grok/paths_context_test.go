package grok

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func Test_GrokConstructionContext_canceled_WSL_lookup_is_not_a_missing_fallback(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	path, err := resolveWindowsWSLGrokAuthPath(ctx, func(runCtx context.Context) ([]byte, error) {
		cancel()
		if !errors.Is(runCtx.Err(), context.Canceled) {
			t.Fatal("lookup did not receive the construction context")
		}
		return nil, errors.New("process terminated")
	})
	if path != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup = %q, %v", path, err)
	}
}

func Test_GrokConstructionContext_cancels_stalled_WSL_fallback_stat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	type discoveryResult struct {
		path string
		err  error
	}
	result := make(chan discoveryResult, 1)
	go func() {
		path, err := discoverCredentialsPath(ctx, "", credentialPathProbes{
			stat: func(path string) (os.FileInfo, error) {
				switch path {
				case filepath.Join(home, ".grok", "auth.json"):
					return nil, os.ErrNotExist
				case filepath.Join(`\\wsl.localhost\Fixture\home\grok`, ".grok", "auth.json"):
					close(started)
					<-finish
					return nil, os.ErrNotExist
				default:
					t.Errorf("unexpected stat target %q", path)
					return nil, os.ErrNotExist
				}
			},
			wsl: func(context.Context) ([]byte, error) {
				return []byte("Fixture\n/home/grok\n"), nil
			},
		})
		result <- discoveryResult{path, err}
	}()
	select {
	case <-started:
	case got := <-result:
		t.Fatalf("discovery bypassed WSL fallback stat: %+v", got)
	case <-time.After(time.Second):
		t.Fatal("WSL fallback stat did not start")
	}
	cancel()
	select {
	case got := <-result:
		if got.path != "" || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("stalled discovery = %+v, want context canceled", got)
		}
	case <-time.After(time.Second):
		t.Fatal("path probe kept the caller blocked after cancel")
	}
}
