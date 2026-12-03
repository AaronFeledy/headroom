package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/sshaccess"
)

const controlDirectoryPath = "/api/v1/providers"
const fixtureBearer = "fixture-provider-control"

func Test_ProviderControl_transport_uses_startup_path_without_migrating_legacy_files(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the migrating resolver already bypasses explicit paths on Windows")
	}
	host, tlsDir := runControlListener(t, "")
	configDir := filepath.Dir(tlsDir)
	path := filepath.Join(configDir, "config.yaml")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(filepath.Dir(configDir), "claude-usage-widget")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	counterpart := filepath.Join(legacy, "config.yaml")
	writeControlBytes(t, counterpart, providersOff)
	client := &http.Client{Timeout: time.Second}
	url := "http://" + host + controlDirectoryPath

	req, err := http.NewRequestWithContext(t.Context(), "PUT", url+"/muse/enabled", strings.NewReader(`{"enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var response struct{ Code string }
	decodeErr := json.NewDecoder(reply.Body).Decode(&response)
	reply.Body.Close()
	if decodeErr != nil || reply.StatusCode != 409 || response.Code != "terms_required" {
		t.Fatalf("refused PUT: status=%d code=%q err=%v", reply.StatusCode, response.Code, decodeErr)
	}
	checkControlHTTP(t, client, "PUT", url+"/muse/enabled", "", 200, "")
	for _, untouched := range []string{path, path + ".lock", counterpart + ".lock"} {
		if _, err := os.Lstat(untouched); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused or no-op PUT touched %s: %v", untouched, err)
		}
	}

	on := strings.Replace(providersOff, "cursor:\n    enabled: false", "cursor:\n    enabled: true", 1)
	writeControlBytes(t, path, on)
	checkControlHTTP(t, client, "PUT", url+"/cursor/enabled", "", 200, "")
	for _, file := range []string{path, counterpart} {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != providersOff {
			t.Fatalf("edit did not preserve the legacy file and only disable Cursor in the startup file: %v", err)
		}
	}
}

func Test_ProviderControl_transport_tokenless_or_TLS_on_real_listener(t *testing.T) {
	for _, tc := range []struct {
		name, token, tlsMode string
	}{
		{"loopback without bearer", "", "off"},
		{"plain with bearer", fixtureBearer, "off"},
		{"TLS plus plain on same port", fixtureBearer, "on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--tls", tc.tlsMode}
			if tc.token != "" {
				args = append(args, "--auth-token", tc.token)
			}
			host, tlsDir := runControlListener(t, "", args...)
			plain := &http.Client{Timeout: time.Second}
			want, code := 200, ""
			if tc.token != "" {
				want, code = 403, "tls_required"
			}
			checkControlHTTP(t, plain, "GET", "http://"+host+controlDirectoryPath, tc.token, want, code)
			checkControlHTTP(t, plain, "PUT", "http://"+host+controlDirectoryPath+"/muse/enabled", tc.token, want, code)
			checkControlHTTP(t, plain, "GET", "http://"+host+"/api/v1/usage", tc.token, 200, "")
			if tc.tlsMode == "on" {
				pem, err := os.ReadFile(filepath.Join(tlsDir, "cert.pem"))
				if err != nil {
					t.Fatal(err)
				}
				roots := x509.NewCertPool()
				if !roots.AppendCertsFromPEM(pem) {
					t.Fatal("generated TLS identity did not parse")
				}
				transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
				t.Cleanup(transport.CloseIdleConnections)
				client := &http.Client{Transport: transport, Timeout: time.Second}
				checkControlHTTP(t, client, "GET", "https://"+host+controlDirectoryPath, tc.token, 200, "")
				checkControlHTTP(t, client, "PUT", "https://"+host+controlDirectoryPath+"/muse/enabled", tc.token, 200, "")
			}
		})
	}
}

func Test_ProviderControl_transport_ssh_uses_trusted_listener_even_with_bearer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SSH receiver is Linux-only")
	}
	home, err := os.MkdirTemp("", "hr-pc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	runControlListener(t, home, "--ssh-access", "--auth-token", fixtureBearer)
	var output bytes.Buffer
	frame := strings.NewReader(`{"schema":1,"method":"GET","path":"/api/v1/providers","body":""}` + "\n")
	if err := sshaccess.ServeStdio(t.Context(), frame, &output, home); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Status int    `json:"status"`
		Body   []byte `json:"body"`
	}
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil || reply.Status != 200 {
		t.Fatalf("SSH directory status = %d, decode error = %v", reply.Status, err)
	}
	checkDirectoryJSON(t, reply.Body)
}

func runControlListener(t *testing.T, home string, extra ...string) (host, tlsDir string) {
	t.Helper()
	root := t.TempDir()
	if home == "" {
		home = root
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("APPDATA", root)
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + root, "APPDATA=" + root}
	path, err := config.DefaultPath(runtime.GOOS, env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeControlBytes(t, path, providersOff)
	ctx, cancel := context.WithCancel(t.Context())
	done, ready := make(chan error, 1), make(chan struct{})
	var addr string
	t.Cleanup(func() {
		cancel()
		if err := awaitControl(t, done); err != nil {
			t.Error(err)
		}
	})
	args := append([]string{"--config", path, "--listen-addr", "127.0.0.1:0"}, extra...)
	go func() {
		done <- runContext(ctx, args, env, discardLogger(), desktopSessionOptions{
			homeDir: home, ready: func(Ready) error { close(ready); return nil },
			listen: func(network, address string) (net.Listener, error) {
				listener, err := net.Listen(network, address)
				if err == nil {
					addr = listener.Addr().String()
				}
				return listener, err
			},
		})
	}()
	awaitControl(t, ready)
	return addr, filepath.Join(filepath.Dir(path), "tls")
}

func checkControlHTTP(t *testing.T, client *http.Client, method, url, token string, status int, code string) {
	t.Helper()
	var body io.Reader
	if method == "PUT" {
		body = strings.NewReader(`{"enabled":false}`)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("%s %s = %v, %v, want %d", method, url, response.StatusCode, err, status)
	}
	if code != "" {
		var decoded struct{ Code string }
		if err := json.Unmarshal(payload, &decoded); err != nil || decoded.Code != code {
			t.Fatalf("provider code = %q, %v, want %q", decoded.Code, err, code)
		}
	} else if method == "GET" && strings.HasSuffix(url, controlDirectoryPath) {
		checkDirectoryJSON(t, payload)
	}
}

func checkDirectoryJSON(t *testing.T, payload []byte) {
	t.Helper()
	var directory struct {
		Providers []struct {
			ID      string
			Enabled bool
		}
	}
	if err := json.Unmarshal(payload, &directory); err != nil || len(directory.Providers) != 8 {
		t.Fatalf("provider directory = %+v, %v", directory, err)
	}
	wantIDs := []string{"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"}
	for i, entry := range directory.Providers {
		if entry.ID != wantIDs[i] || entry.Enabled {
			t.Fatalf("directory entry %d = %+v, want %s off", i, entry, wantIDs[i])
		}
	}
}
