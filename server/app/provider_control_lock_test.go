package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
)

var claudeOnConfig = strings.Replace(providersOff, "claude:\n    enabled: false", "claude:\n    enabled: true", 1)
var disableClaude = api.ProviderRequest{ID: "claude", Enabled: false}

func Test_ProviderControl_disable_waits_for_the_store_lock(t *testing.T) {
	for _, tc := range []struct {
		name string
		data func() string
		want error
	}{
		{"armed", armedClaudeFixture, accountconfig.ErrAutomaticResetArmed},
		{"unreadable", func() string { return "{" }, accountconfig.ErrAutomaticResetUnverified},
		{"empty", func() string { return `{"version":1,"providers":{}}` }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, cfg := newControlFixture(t, claudeOnConfig)
			store := resetauto.New(resetauto.Options{Dir: cfg.ResetAutomationDir})
			lock, err := store.Hold(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			started, finished := make(chan struct{}), make(chan error, 1)
			go func() {
				close(started)
				_, err := control.SetEnabled(t.Context(), disableClaude)
				finished <- err
			}()
			awaitControl(t, started)
			// Shared admission is held before the mutation waits on the store.
			waitForExclusiveControlAdmission(t, control, finished)
			writeControlBytes(t, filepath.Join(cfg.ResetAutomationDir, "authorizations.json"), tc.data())
			closeControlLock(t, lock)
			if err := awaitControl(t, finished); !errors.Is(err, tc.want) {
				t.Fatalf("disable = %v, want %v", err, tc.want)
			}
			if tc.want != nil {
				assertControlUnchanged(t, control, "Claude", true, claudeOnConfig)
			} else {
				assertControlUnchanged(t, control, "Claude", false, providersOff)
			}
		})
	}
}

func Test_ProviderControl_disable_times_out_on_a_held_config_lock(t *testing.T) {
	control, cfg := newControlFixture(t, claudeOnConfig)
	control.timeout = 75 * time.Millisecond
	lock := holdControlConfig(t, control, t.Context())
	if _, err := control.SetEnabled(t.Context(), disableClaude); !errors.Is(err, accountconfig.ErrConfigBusy) {
		t.Fatalf("config lock wait = %v", err)
	}
	closeControlLock(t, lock)
	assertControlUnchanged(t, control, "Claude", true, claudeOnConfig)
	if p := control.Providers(t.Context())[0]; p.LockedBy != nil {
		t.Fatalf("transient lock timeout was remembered: %+v", p)
	}
	other := resetauto.New(resetauto.Options{Dir: cfg.ResetAutomationDir})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	lock, err := other.Hold(ctx)
	if err != nil {
		t.Fatalf("store lock not released after config timeout: %v", err)
	}
	if _, err := control.SetEnabled(t.Context(), disableClaude); !errors.Is(err, accountconfig.ErrAutomaticResetUnverified) {
		t.Fatalf("store lock wait = %v", err)
	}
	configLock := holdControlConfig(t, control, ctx)
	closeControlLock(t, configLock)
	closeControlLock(t, lock)
	assertControlUnchanged(t, control, "Claude", true, claudeOnConfig)
}

func Test_ProviderControl_disable_times_out_on_a_held_in_process_gate(t *testing.T) {
	control, _ := newControlFixture(t, claudeOnConfig)
	control.timeout = 30 * time.Millisecond
	control.mutex <- struct{}{}
	_, err := control.SetEnabled(t.Context(), disableClaude)
	<-control.mutex
	if !errors.Is(err, accountconfig.ErrConfigBusy) {
		t.Fatalf("provider mutex wait = %v", err)
	}
	release, err := control.admission.Acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = control.SetEnabled(t.Context(), disableClaude)
	release()
	if !errors.Is(err, accountconfig.ErrAutomaticResetUnverified) {
		t.Fatalf("admission wait = %v", err)
	}
	assertControlUnchanged(t, control, "Claude", true, claudeOnConfig)
	control.timeout = time.Second
	if result, err := control.SetEnabled(t.Context(), disableClaude); err != nil || !result.Changed {
		t.Fatalf("disable after gate release = %+v, %v", result, err)
	}
}

func Test_ProviderControl_flip_runs_before_the_file_lock_is_released(t *testing.T) {
	for _, runtimeOnly := range []bool{false, true} {
		name := "write"
		if runtimeOnly {
			name = "runtime only"
		}
		t.Run(name, func(t *testing.T) {
			control, cfg := newControlFixture(t, claudeOnConfig)
			if runtimeOnly {
				writeControlBytes(t, control.target.Path, providersOff)
			}
			covered := false
			control.edit = func(ctx context.Context, target accountconfig.Target, request accountconfig.ProviderRequest) (accountconfig.ProviderEdit, error) {
				apply := request.Apply
				request.Apply = func(edit accountconfig.ProviderEdit) {
					apply(edit)
					covered = true
					if control.poller.Enabled("Claude") {
						t.Error("runtime was not flipped inside the writer callback")
					}
					verifyControlLockHeld(t, context.DeadlineExceeded, func(ctx context.Context) (io.Closer, error) {
						return credstore.LockFile(ctx, control.target.Path+".lock")
					})
					verifyControlLockHeld(t, resetauto.ErrStateUnavailable, resetauto.New(resetauto.Options{Dir: cfg.ResetAutomationDir}).Hold)
				}
				return accountconfig.SetProviderEnabled(ctx, target, request)
			}
			change, err := control.SetEnabled(t.Context(), disableClaude)
			if err != nil || !change.Changed || !covered {
				t.Fatalf("disable = %+v, %v, applied callback=%v", change, err, covered)
			}
			assertControlUnchanged(t, control, "Claude", false, providersOff)
			lock := holdControlConfig(t, control, t.Context())
			closeControlLock(t, lock)
			storeLock, err := control.automation.Hold(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			closeControlLock(t, storeLock)
		})
	}
}

func Test_ProviderControl_no_automation_directory_still_allows_disable(t *testing.T) {
	control, _ := newControlFixture(t, claudeOnConfig)
	control.automation = resetauto.New(resetauto.Options{})
	change, err := control.SetEnabled(t.Context(), disableClaude)
	if err != nil || !change.Changed || control.poller.Enabled("Claude") {
		t.Fatalf("disable with no store = %+v, %v", change, err)
	}
}

func holdControlConfig(t *testing.T, control *providerControl, ctx context.Context) io.Closer {
	t.Helper()
	lock, err := credstore.LockFile(ctx, control.target.Path+".lock")
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func verifyControlLockHeld(t *testing.T, want error, hold func(context.Context) (io.Closer, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	lock, err := hold(ctx)
	if err == nil && lock != nil {
		closeControlLock(t, lock)
	}
	if !errors.Is(err, want) || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Errorf("competing lock = %v, want %v at deadline", err, want)
	}
}

func waitForExclusiveControlAdmission(t *testing.T, control *providerControl, finished <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for ctx.Err() == nil {
		select {
		case err := <-finished:
			t.Fatalf("disable returned before the store lock was released: %v", err)
		default:
		}
		probe, stop := context.WithTimeout(ctx, time.Millisecond)
		release, err := control.admission.Acquire(probe, false)
		stop()
		if errors.Is(err, context.DeadlineExceeded) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	t.Fatal("disable never acquired admission")
}

func armedClaudeFixture() string {
	now := time.Now().UTC()
	return fmt.Sprintf(`{"version":1,"providers":{"claude":{"armed_at":%q,"window_ends_at":%q,"account_fingerprint":%q,"kinds":["weekly"]}}}`,
		now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), strings.Repeat("a", 64))
}

func Test_buildPoller_all_off_keeps_clients_but_constructs_no_Grok(t *testing.T) {
	_, cfg := newControlFixture(t, providersOff)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	built, err := buildPoller(cfg, discardLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if built.claude == nil || built.codex == nil || built.cursor == nil || built.muse == nil || built.grok != nil {
		t.Fatal("disabled providers constructed the wrong set of clients")
	}
	if names, entries := built.poller.EnabledNames(), built.poller.PollAll(t.Context()); len(names) != 0 || len(entries) != 0 {
		t.Fatalf("all-off startup enabled %v with %d readings", names, len(entries))
	}
	// The remaining clients have no direct API pointer. A duplicate tells
	// whether they were registered without needing to start a real poll.
	for _, name := range []string{"Claude", "Codex", "Cursor", "OpenCodeGo", "MuseCode", "Antigravity", "Muse"} {
		if err := built.poller.Register(controlProvider{name}, false); !errors.Is(err, poller.ErrInvalidProvider) {
			t.Fatalf("%s not registered: %v", name, err)
		}
	}
}
