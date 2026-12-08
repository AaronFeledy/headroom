package accounts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func fixture(t *testing.T) (Options, *bytes.Buffer, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("APPDATA", filepath.Join(home, "config"))
	out := &bytes.Buffer{}
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "APPDATA=" + filepath.Join(home, "config")}
	return Options{Env: env, Stdout: out, Stderr: out, Stdin: strings.NewReader(""),
		SignIn: func(context.Context, string) accountconfig.SignIn {
			return accountconfig.SignIn{State: "signed_in", SourceKind: "cli", SourceName: "synthetic credentials"}
		},
		Login: func(context.Context, string, io.Reader, io.Writer, io.Writer, []string) error {
			t.Fatal("unexpected login")
			return nil
		},
		Tools: &fakeTools{t: t, status: providercli.Status{Command: "agy", State: "present", Installable: true},
			found: providercli.Found{Path: "/synthetic/bin/agy", Origin: "user"}},
		Interactive: func() bool { return false },
		ToolLogin: func(context.Context, string, io.Reader, io.Writer, io.Writer, []string) error {
			t.Fatal("unexpected tool login")
			return nil
		},
	}, out, filepath.Join(home, "server.yaml")
}

// fakeTools stands in for the host's provider CLIs. Install and Remove fail
// the test unless the test sets them.
type fakeTools struct {
	t         *testing.T
	status    providercli.Status
	found     providercli.Found
	locateErr error
	install   func(context.Context, func(providertool.Event)) (providertool.Result, error)
	remove    func(context.Context) (bool, error)
	installs  int
}

func (f *fakeTools) Status(string) providercli.Status { return f.status }

func (f *fakeTools) Locate(string) (providercli.Found, error) { return f.found, f.locateErr }

func (f *fakeTools) Install(ctx context.Context, _ string, progress func(providertool.Event)) (providertool.Result, error) {
	f.installs++
	if f.install == nil {
		f.t.Fatal("unexpected install")
	}
	return f.install(ctx, progress)
}

func (f *fakeTools) Remove(ctx context.Context, _ string) (bool, error) {
	if f.remove == nil {
		f.t.Fatal("unexpected remove")
	}
	return f.remove(ctx)
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
