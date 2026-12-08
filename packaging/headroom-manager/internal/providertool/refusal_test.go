package providertool_test

import (
	"archive/tar"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// assertNothingPublished requires no slot, no staging, and no active.json.
func assertNothingPublished(t *testing.T, e *env) {
	t.Helper()
	dir := e.dir()
	if names := slots(t, dir); len(names) != 0 {
		t.Errorf("versions = %v, want empty", names)
	}
	if _, err := os.Lstat(filepath.Join(dir, providercli.PointerFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("active.json exists: %v", err)
	}
}

func TestManifestRefusals(t *testing.T) {
	const good = "https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.26-20261208/linux-x64/cli_linux_x64.tar.gz"
	digest := strings.Repeat("ab", 64)
	manifest := func(version, url, sha string) string {
		return `{"version":"` + version + `","url":"` + url + `","sha512":"` + sha + `"}`
	}
	cases := []struct {
		name, code string
		answer     handler
	}{
		{"http URL", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "https:", "http:", 1), digest)))},
		{"other host", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "storage.googleapis.com", "storage.example.com", 1), digest)))},
		{"other bucket prefix", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "antigravity-public", "antigravity-private", 1), digest)))},
		{"another platform's folder", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "/linux-x64/", "/darwin-arm/", 1), digest)))},
		{"another platform's file", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "cli_linux_x64.tar.gz", "cli_mac_arm64.tar.gz", 1), digest)))},
		{"query string", "manifest_invalid", serve(200, []byte(manifest("1.5.26", good+"?alt=media", digest)))},
		{"user info", "manifest_invalid", serve(200, []byte(manifest("1.5.26", strings.Replace(good, "https://", "https://user@", 1), digest)))},
		{"non-semver version", "manifest_invalid", serve(200, []byte(manifest("1.5", strings.Replace(good, "1.5.26-", "1.5-", 1), digest)))},
		{"six-digit part", "manifest_invalid", serve(200, []byte(manifest("1.5.123456", strings.Replace(good, "1.5.26-", "1.5.123456-", 1), digest)))},
		{"short sha512", "manifest_invalid", serve(200, []byte(manifest("1.5.26", good, digest[:127])))},
		{"body over 16 KiB", "manifest_invalid", serve(200, []byte(`{"padding":"`+strings.Repeat("x", 16<<10)+`",`+manifest("1.5.26", good, digest)[1:]))},
		{"status 404", "manifest_unavailable", serve(404, nil)},
		{"redirect", "manifest_unavailable", func(request *http.Request) (*http.Response, error) {
			response := respond(request, http.StatusFound, nil)
			response.Header.Set("Location", good)
			return response, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, linuxAMD64)
			e.transport.route(e.manifestURL(), tc.answer)
			_, err := e.installer(providertool.Hooks{}).Install(context.Background())
			if err == nil || providertool.Code(err) != tc.code {
				t.Fatalf("Install = %v (%s), want %s", err, providertool.Code(err), tc.code)
			}
			if e.transport.total() != 1 {
				t.Fatalf("requests = %d, want only the manifest", e.transport.total())
			}
			assertNothingPublished(t, e)
		})
	}
}

func TestDownloadRefusalsKeepTheEarlierCopy(t *testing.T) {
	cases := []struct {
		name, code string
		cap        int64
		answer     func(release) handler
		claim      func(release) string
	}{
		{name: "checksum mismatch", code: "checksum_mismatch", claim: func(release) string { return strings.Repeat("0", 128) }},
		{name: "body over the cap", code: "download_failed", cap: 64, answer: func(r release) handler {
			return func(request *http.Request) (*http.Response, error) {
				response := respond(request, http.StatusOK, r.body)
				response.ContentLength = -1
				return response, nil
			}
		}},
		{name: "Content-Length over the cap", code: "download_failed", cap: 64},
		{name: "redirect", code: "download_failed", answer: func(r release) handler {
			return func(request *http.Request) (*http.Response, error) {
				response := respond(request, http.StatusFound, nil)
				response.Header.Set("Location", r.url)
				return response, nil
			}
		}},
		{name: "truncated body", code: "download_failed", answer: func(r release) handler {
			return func(request *http.Request) (*http.Response, error) {
				response := respond(request, http.StatusOK, r.body)
				response.ContentLength += 10
				return response, nil
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, linuxAMD64)
			e.publish(e.release("1.5.26", []byte("old agy\n")))
			if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
				t.Fatal(err)
			}
			before, _ := e.search.Locate()
			next := e.release("1.5.27", []byte(strings.Repeat("new agy ", 64)))
			if tc.claim != nil {
				next.sha512 = tc.claim(next)
			}
			e.publish(next)
			if tc.answer != nil {
				e.transport.route(next.url, tc.answer(next))
			}
			_, err := e.installer(providertool.Hooks{ByteCap: tc.cap}).Install(context.Background())
			if err == nil || providertool.Code(err) != tc.code {
				t.Fatalf("Install = %v (%s), want %s", err, providertool.Code(err), tc.code)
			}
			if names := slots(t, before.Dir); len(names) != 1 {
				t.Fatalf("versions = %v", names)
			}
			if found, err := e.search.Locate(); err != nil || found != before {
				t.Fatalf("Locate = %+v %v, want %+v", found, err, before)
			}
		})
	}
}

func TestArchiveRefusals(t *testing.T) {
	payload := []byte("synthetic agy\n")
	regular := func(name string, body []byte) tarEntry { return tarEntry{name: name, flag: tar.TypeReg, body: body} }
	cases := []struct {
		name     string
		entries  []tarEntry
		trailing []byte
	}{
		{"two entries", []tarEntry{regular("antigravity", payload), regular("README", payload)}, nil},
		{"symlink entry", []tarEntry{{name: "antigravity", flag: tar.TypeSymlink, link: "/bin/sh"}}, nil},
		{"directory entry", []tarEntry{{name: "antigravity/", flag: tar.TypeDir}}, nil},
		{"parent path", []tarEntry{regular("../antigravity", payload)}, nil},
		{"file named agy", []tarEntry{regular("agy", payload)}, nil},
		{"empty file", []tarEntry{regular("antigravity", nil)}, nil},
		{"bytes after the entry", []tarEntry{regular("antigravity", payload)}, []byte("junk")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, linuxAMD64)
			r := e.release("1.5.26", payload)
			r.body = tarGz(t, tc.entries, tc.trailing)
			r.sha512 = digest(r.body)
			e.publish(r)
			_, err := e.installer(providertool.Hooks{}).Install(context.Background())
			if !errors.Is(err, providertool.ErrArchive) || providertool.Code(err) != "archive_invalid" {
				t.Fatalf("Install = %v (%s)", err, providertool.Code(err))
			}
			assertNothingPublished(t, e)
		})
	}
}

func TestInstallAndRemoveAreBusyWhileAnInstallRuns(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("agy\n"))
	e.publish(r)
	entered := make(chan struct{})
	release := make(chan struct{})
	e.transport.route(e.manifestURL(), func(request *http.Request) (*http.Response, error) {
		close(entered)
		select {
		case <-release:
		case <-request.Context().Done():
		}
		return respond(request, http.StatusOK, r.manifest()), nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := e.installer(providertool.Hooks{}).Install(context.Background())
		done <- err
	}()
	<-entered
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); !errors.Is(err, providertool.ErrBusy) || providertool.Code(err) != "busy" {
		t.Errorf("second Install = %v", err)
	}
	if removed, err := e.installer(providertool.Hooks{}).Remove(context.Background()); removed || !errors.Is(err, providertool.ErrBusy) {
		t.Errorf("Remove = %v %v", removed, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
