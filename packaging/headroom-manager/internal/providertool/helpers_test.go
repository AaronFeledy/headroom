package providertool_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli/providerclitest"
)

const manifestPrefix = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"

var (
	linuxAMD64   = providercli.Platform{Key: "linux_amd64", Executable: "antigravity"}
	windowsAMD64 = providercli.Platform{Key: "windows_amd64", Executable: "agy.exe"}
)

// handler answers one URL for the fake transport.
type handler func(*http.Request) (*http.Response, error)

// fakeTransport answers only registered URLs and fails the test on any other
// request, or on a request that carries a credential or cookie.
type fakeTransport struct {
	t      *testing.T
	mu     sync.Mutex
	routes map[string]handler
	counts map[string]int
}

func (f *fakeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	url := request.URL.String()
	f.mu.Lock()
	f.counts[url]++
	route := f.routes[url]
	f.mu.Unlock()
	if request.Method != http.MethodGet || request.Header.Get("Cookie") != "" || request.Header.Get("Authorization") != "" {
		f.t.Errorf("request %s %s carried a credential or used another method", request.Method, url)
	}
	if route == nil {
		f.t.Errorf("unexpected request %s", url)
		return nil, errors.New("unexpected request")
	}
	return route(request)
}

func (f *fakeTransport) route(url string, answer handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[url] = answer
}

func (f *fakeTransport) count(url string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[url]
}

func (f *fakeTransport) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	sum := 0
	for _, n := range f.counts {
		sum += n
	}
	return sum
}

func respond(request *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request}
}

func serve(status int, body []byte) handler {
	return func(request *http.Request) (*http.Response, error) { return respond(request, status, body), nil }
}

// env is one hermetic home with Headroom's root at <home>/headroom.
type env struct {
	t         *testing.T
	home      string
	root      string
	search    providercli.Search
	transport *fakeTransport
}

func newEnv(t *testing.T, platform providercli.Platform) *env {
	t.Helper()
	return newEnvAt(t, platform, "headroom")
}

// newEnvAt puts Headroom's root at <home>/<relative>.
func newEnvAt(t *testing.T, platform providercli.Platform, relative string) *env {
	t.Helper()
	home := providerclitest.TempHome(t)
	root := filepath.Join(home, relative)
	tool, _ := providercli.Lookup("antigravity")
	search := providercli.Search{Tool: tool, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Home: home,
		Env: func(name string) string {
			if name == "HEADROOM_INSTALL_ROOT" {
				return root
			}
			return ""
		},
		Candidates: []string{},
		LookPath:   func(string) (string, error) { return "", errors.New("not on PATH") },
		Platform:   &platform}
	t.Cleanup(func() { restoreWriteBits(home) })
	return &env{t: t, home: home, root: root, search: search,
		transport: &fakeTransport{t: t, routes: map[string]handler{}, counts: map[string]int{}}}
}

func (e *env) installer(h providertool.Hooks) providertool.Installer {
	return providertool.WithHooks(providertool.Installer{Search: e.search, Transport: e.transport}, h)
}

func (e *env) dir() string {
	dir, err := e.search.Dir()
	if err != nil {
		e.t.Fatal(err)
	}
	return dir
}

func (e *env) manifestURL() string { return manifestPrefix + e.search.Platform.Key + ".json" }

// release is one synthetic Google release for the env's platform.
type release struct {
	version, url string
	payload      []byte // the executable
	body         []byte // what the release URL serves
	sha512       string // what the manifest claims
}

var artifactPaths = map[string]string{
	"linux_amd64":   "linux-x64/cli_linux_x64.tar.gz",
	"windows_amd64": "windows-x64/cli_windows_x64.exe",
}

func (e *env) release(version string, payload []byte) release {
	e.t.Helper()
	body := payload
	if e.search.Platform.Key != "windows_amd64" {
		body = tarGz(e.t, []tarEntry{{name: "antigravity", flag: tar.TypeReg, body: payload}}, nil)
	}
	url := "https://storage.googleapis.com/antigravity-public/antigravity-cli/" + version + "-20261208/" + artifactPaths[e.search.Platform.Key]
	return release{version: version, url: url, payload: payload, body: body, sha512: digest(body)}
}

func (r release) manifest() []byte {
	data, _ := json.Marshal(map[string]string{"version": r.version, "url": r.url, "sha512": r.sha512, "extra": "ignored"})
	return data
}

// publish serves r's manifest and body.
func (e *env) publish(r release) {
	e.transport.route(e.manifestURL(), serve(http.StatusOK, r.manifest()))
	e.transport.route(r.url, serve(http.StatusOK, r.body))
}

func digest(data []byte) string {
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:])
}

// snapshot is the recursive listing of root with every mode, size, link
// target, and file digest.
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var listing strings.Builder
	_ = filepath.WalkDir(root, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(&listing, "%s error %v\n", name, err)
			return nil
		}
		info, err := os.Lstat(name)
		if err != nil {
			fmt.Fprintf(&listing, "%s lstat %v\n", name, err)
			return nil
		}
		fmt.Fprintf(&listing, "%s %v %d", name, info.Mode(), info.Size())
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(name)
			fmt.Fprintf(&listing, " -> %s", target)
		case info.Mode().IsRegular():
			data, readErr := os.ReadFile(name)
			fmt.Fprintf(&listing, " %s %v", digest(data)[:16], readErr)
		}
		listing.WriteString("\n")
		return nil
	})
	return listing.String()
}

// slots lists the slot and staging entries under versions/.
func slots(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, providercli.VersionsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func activeSlot(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, providercli.PointerFile))
	if err != nil {
		t.Fatal(err)
	}
	var pointer providercli.Pointer
	if err = json.Unmarshal(data, &pointer); err != nil {
		t.Fatal(err)
	}
	return pointer.Slot
}

func restoreWriteBits(root string) {
	_ = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(name, 0o700)
		}
		return nil
	})
}

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix modes and links; the Windows DACL test runs on a native runner")
	}
}
