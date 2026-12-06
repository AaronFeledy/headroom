package resetauto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func Test_Pending_checks_seeded_state_without_writing(t *testing.T) {
	const now = "2026-12-03T12:00:00Z"
	clock, err := time.Parse(time.RFC3339, now)
	if err != nil {
		t.Fatal(err)
	}
	armed := func(end string) string {
		return fmt.Sprintf(`{"version":1,"providers":{"codex":{"armed_at":%q,"window_ends_at":%q,"account_fingerprint":%q}}}`,
			now, end, strings.Repeat("a", 64))
	}
	for _, tc := range []struct {
		name, contents string
		dir, nonFile   bool
		pending        bool
		err            error
	}{
		{name: "no directory"},
		{name: "no file", dir: true},
		{name: "armed", contents: armed("2026-12-04T12:00:00Z"), pending: true},
		{name: "expired", contents: armed(now)},
		{name: "requested", contents: `{"version":1,"providers":{"codex":{"last_event":{"at":"2026-12-03T11:59:55Z","event":"requested"}}}}`, pending: true},
		{name: "damaged", contents: `{`, err: ErrStateUnavailable},
		{name: "oversized", contents: strings.Repeat(" ", maxStateBytes+1), err: ErrStateUnavailable},
		{name: "not regular", nonFile: true, err: ErrStateUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "store")
			store := NewStore(dir)
			store.now = func() time.Time { return clock }
			path := filepath.Join(dir, stateFileName)
			switch {
			case tc.nonFile:
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case tc.contents != "":
				writeStateFile(t, store, tc.contents)
			case tc.dir:
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			got, err := store.Pending(ProviderCodex)
			if got != tc.pending || !errors.Is(err, tc.err) {
				t.Fatalf("Pending=%v,%v want %v,%v", got, err, tc.pending, tc.err)
			}
			if info, err := os.Stat(dir); tc.nonFile || tc.dir || tc.contents != "" {
				if err != nil || !info.IsDir() {
					t.Fatalf("store directory changed: %v", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("created store directory: %v", err)
			}
			if _, err := os.Stat(store.lockPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("created store lock: %v", err)
			}
			if tc.contents != "" {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != tc.contents {
					t.Fatalf("state bytes changed: %v", err)
				}
			}
		})
	}
}

func Test_Pending_hold_excludes_a_second_lock_holder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	store := NewStore(dir)
	a := New(Options{Dir: dir})
	now := time.Now().UTC().Truncate(time.Second)
	writeStateFile(t, store, fmt.Sprintf(`{"version":1,"providers":{"codex":{"armed_at":%q,"window_ends_at":%q,"account_fingerprint":%q}}}`,
		now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), strings.Repeat("a", 64)))
	first, err := a.Hold(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if first != nil {
			first.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Millisecond)
	defer cancel()
	if second, err := store.lock(ctx); !errors.Is(err, ErrStateUnavailable) || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("mutation lock was not excluded: %v; context: %v", err, ctx.Err())
	}
	if got, err := a.Pending(ProviderCodex); !got || err != nil {
		t.Fatalf("unlocked Pending while held: %v, %v", got, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	first = nil
	acquire, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	second, err := store.lock(acquire)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}
