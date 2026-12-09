package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeHelpBypassesManagedRegistration(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HEADROOM_INSTALL_ROOT", root)
	t.Setenv("SYSTEMD_EXEC_PID", "1")
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := managedServe(context.Background(), []string{"--help"}, []string{"HEADROOM_INSTALL_ROOT=" + root, "SYSTEMD_EXEC_PID=1"}, logger, "test", strings.NewReader(""), &output)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "runtime", "managed-serve.json")); !os.IsNotExist(statErr) {
		t.Fatalf("serve help created a managed receipt: %v", statErr)
	}
}

func TestServeCheckConfigAndTrailingHelpBypassManagedRegistration(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("listen_addr: 127.0.0.1:7823\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEADROOM_INSTALL_ROOT", root)
	t.Setenv("SYSTEMD_EXEC_PID", "1")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	env := []string{"HEADROOM_INSTALL_ROOT=" + root, "SYSTEMD_EXEC_PID=1"}

	var out bytes.Buffer
	if err := managedServe(context.Background(), []string{"--check-config", "--config", cfgPath}, env, logger, "test", strings.NewReader(""), &out); err != nil {
		t.Fatalf("serve --check-config failed: %v", err)
	}
	if !strings.Contains(out.String(), "config ok: "+cfgPath) {
		t.Fatalf("unexpected check-config output: %q", out.String())
	}
	if _, statErr := os.Stat(filepath.Join(root, "runtime", "managed-serve.json")); !os.IsNotExist(statErr) {
		t.Fatalf("serve --check-config created a managed receipt: %v", statErr)
	}

	out.Reset()
	if err := managedServe(context.Background(), []string{"--config", cfgPath, "--help"}, env, logger, "test", strings.NewReader(""), &out); err != nil {
		t.Fatalf("serve --config --help failed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "runtime", "managed-serve.json")); !os.IsNotExist(statErr) {
		t.Fatalf("serve --config --help created a managed receipt: %v", statErr)
	}
}

func TestDesktopLaunchEnvironmentStripsCLILauncherVars(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HEADROOM_LAUNCHER_PATH=/home/u/.local/bin/headroom",
		"HEADROOM_INSTALL_ROOT=/home/u/.local/share/headroom",
		"HEADROOM_ACTIVE_VERSION=3.9.0",
		"HEADROOM_PUBLIC_LAUNCHER_PID=123",
		"HEADROOM_PUBLIC_LAUNCHER_PATH=/home/u/.local/bin/headroom",
		"HEADROOM_PUBLIC_LAUNCHER_TOKEN=secret",
		"DISPLAY=:0",
	}
	got := desktopLaunchEnvironment(base)
	if len(got) != 2 || got[0] != "PATH=/usr/bin" || got[1] != "DISPLAY=:0" {
		t.Fatalf("desktopLaunchEnvironment = %q, want only PATH and DISPLAY", got)
	}
}
